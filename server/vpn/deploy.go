package vpn

// 一键部署：把「装守护进程 → 写配置 → 起服务 → 校验监听」串成一次可观察的动作。
//
// 之前的做法是给用户三段命令让他自己贴进终端（0.38.1 的 accelInstallSteps）。
// 那仍然是「配置环境」：要会 apt、要会编译、要知道在哪个目录执行、出错要自己看日志。
// 实测下来最常见的结局是 apt 报 Unable to locate package 之后就停在那里，
// 后台一直显示「连接被拒绝」——因为确实没有进程在监听。
//
// 这里把同样的命令交给 nps 自己跑，并在页面上逐步显示进度与输出。
// 前置条件（Linux / root / systemd）在动手前就判掉，不满足时直接说明原因。

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// 任务状态
const (
	DeployRunning = "running"
	DeployOK      = "ok"
	DeployFailed  = "fail"
)

// 单步状态
const (
	StepPending = "pending"
	StepRunning = "running"
	StepOK      = "ok"
	StepFailed  = "fail"
	StepSkip    = "skip"
)

// accelSourceDir 是源码克隆位置。固定路径而不是临时目录：
// 编译失败后用户能自己进去看，重试时也不用重新拉一遍。
const accelSourceDir = "/tmp/accel-ppp"

// deployStepOutputLimit 限制单步保留的输出长度。编译报错可能上千行，
// 全部塞进页面既没用又会把响应撑大；尾部才是错误的落点。
const deployStepOutputLimit = 4000

// DeployStep 是部署过程中的一个动作
type DeployStep struct {
	// Key 是步骤名的机器码，页面按它取词条
	Key string `json:"key"`
	// Cmd 是实际执行的命令原文，失败时用户能直接复制到终端重跑
	Cmd string `json:"cmd,omitempty"`
	// State 是 StepPending / StepRunning / StepOK / StepFailed / StepSkip
	State  string `json:"state"`
	Output string `json:"output,omitempty"`
}

// DeployTask 是一次部署的进度快照
type DeployTask struct {
	ID        string       `json:"id"`
	Protocol  string       `json:"protocol"`
	Backend   string       `json:"backend"`
	State     string       `json:"state"`
	Err       string       `json:"err,omitempty"`
	Steps     []DeployStep `json:"steps"`
	StartedAt int64        `json:"started_at"`
}

// EnvBlockedError 表示本机不满足一键部署的前置条件。
// 带上机器码是为了让页面能显示对应语言的说明，而不是一句英文错误。
type EnvBlockedError struct {
	Block    string
	Protocol string
}

func (e *EnvBlockedError) Error() string {
	return fmt.Sprintf("cannot deploy %s on this host: %s", e.Protocol, e.Block)
}

// deployer 持有正在跑与最近跑完的任务。
// 同一协议同时只允许一个任务：两次 apt-get 并行会互相锁住 dpkg。
type deployer struct {
	mu      sync.Mutex
	tasks   map[string]*DeployTask
	order   []string
	running map[string]string
}

const deployTaskKeep = 8

var theDeployer = &deployer{
	tasks:   make(map[string]*DeployTask),
	running: make(map[string]string),
}

// StartDeploy 起一个后台部署任务并立刻返回任务快照。
// files 是要写入守护进程的配置文件（配置、账号表、上报脚本）；为空表示只装不写配置。
func StartDeploy(protocol string, files []ConfigFile) (*DeployTask, error) {
	protocol = strings.ToLower(strings.TrimSpace(protocol))
	env := InspectBackend(protocol)
	if env.Block != EnvOK {
		return nil, &EnvBlockedError{Block: env.Block, Protocol: protocol}
	}
	// 已安装不再拒绝：改端口、改账号、加协议都要重写配置再重启，
	// 拒绝等于装好之后后台就再也改不动了

	theDeployer.mu.Lock()
	if id, busy := theDeployer.running[protocol]; busy {
		task := theDeployer.tasks[id]
		theDeployer.mu.Unlock()
		if task != nil {
			return task, nil
		}
		return nil, errors.New("another deploy of " + protocol + " is already running")
	}
	task := &DeployTask{
		ID:        deployID(protocol),
		Protocol:  protocol,
		Backend:   env.Backend,
		State:     DeployRunning,
		Steps:     buildDeploySteps(env),
		StartedAt: time.Now().Unix(),
	}
	theDeployer.tasks[task.ID] = task
	theDeployer.running[protocol] = task.ID
	theDeployer.order = append(theDeployer.order, task.ID)
	theDeployer.prune()
	theDeployer.mu.Unlock()

	go runDeploy(task.ID, env, files)
	return snapshot(task), nil
}

// DeployStatus 取任务快照，第二个返回值为 false 表示没有这个任务
func DeployStatus(id string) (DeployTask, bool) {
	theDeployer.mu.Lock()
	defer theDeployer.mu.Unlock()
	task, ok := theDeployer.tasks[id]
	if !ok {
		return DeployTask{}, false
	}
	return *snapshot(task), true
}

// LastDeploy 返回某协议最近一次任务，页面刷新后能接着显示上次的结果
func LastDeploy(protocol string) (DeployTask, bool) {
	protocol = strings.ToLower(strings.TrimSpace(protocol))
	theDeployer.mu.Lock()
	defer theDeployer.mu.Unlock()
	for i := len(theDeployer.order) - 1; i >= 0; i-- {
		task := theDeployer.tasks[theDeployer.order[i]]
		if task != nil && task.Protocol == protocol {
			return *snapshot(task), true
		}
	}
	return DeployTask{}, false
}

// snapshot 复制一份任务，调用方拿不到内部指针，避免轮询时读到写了一半的切片
func snapshot(task *DeployTask) *DeployTask {
	out := *task
	out.Steps = append([]DeployStep(nil), task.Steps...)
	return &out
}

// prune 只保留最近若干个任务，长时间运行的 nps 不该无限堆进度记录
func (d *deployer) prune() {
	for len(d.order) > deployTaskKeep {
		id := d.order[0]
		d.order = d.order[1:]
		delete(d.tasks, id)
	}
}

func deployID(protocol string) string {
	return fmt.Sprintf("%s-%d", protocol, time.Now().UnixNano())
}

// deployCommand 是一条要执行的命令
type deployCommand struct {
	Key  string
	Args []string
}

func (c deployCommand) show() string { return strings.Join(c.Args, " ") }

// DeployStepKeys 返回部署过程中可能出现过的全部步骤 key。
// 模板里写的是 word-vpndeploystep{{.Key}}，属于运行期拼接，静态扫描 views 抓不到，
// 所以由这里给出清单供语言串测试逐个核对。
func DeployStepKeys() []string {
	return []string{
		"check", "install", "deps", "source", "configure",
		"build", "installbin", "unit", "config", "load", "start", "network", "verify",
	}
}

// DeployStepStates 是步骤可能出现的状态，页面按 word-vpndeploystepstate<状态> 取词条
func DeployStepStates() []string {
	return []string{StepPending, StepRunning, StepOK, StepFailed, StepSkip}
}

// buildDeploySteps 生成步骤清单。真正的取舍在执行时做：
// 源里有包就直接装、没有才编译，所以「编译」这几步会显示成 skip。
func buildDeploySteps(env HostEnv) []DeployStep {
	steps := []DeployStep{{Key: "check", State: StepPending}}
	if !env.Reconfigure {
		steps = append(steps,
			DeployStep{Key: "install", State: StepPending},
			DeployStep{Key: "deps", State: StepPending},
			DeployStep{Key: "source", State: StepPending},
			DeployStep{Key: "configure", State: StepPending},
			DeployStep{Key: "build", State: StepPending},
			DeployStep{Key: "installbin", State: StepPending},
		)
	}
	if env.Systemd {
		steps = append(steps, DeployStep{Key: "unit", State: StepPending})
	}
	if env.Backend == "accel-ppp" {
		// accel-pppd 读的是单个配置文件，由 nps 直接写盘
		steps = append(steps, DeployStep{Key: "config", State: StepPending})
	} else {
		// strongSwan 的配置由 swanctl --load-all 加载，需要额外一步
		steps = append(steps, DeployStep{Key: "config", State: StepPending}, DeployStep{Key: "load", State: StepPending})
	}
	if env.Systemd {
		steps = append(steps, DeployStep{Key: "start", State: StepPending})
	}
	if env.Backend == "accel-ppp" {
		// 网络放行与 MSS 钳制：不做这一步客户端能拨上但上不了网
		steps = append(steps, DeployStep{Key: "network", State: StepPending})
	}
	steps = append(steps, DeployStep{Key: "verify", State: StepPending})
	return steps
}

// runDeploy 真正执行部署。任何一步失败就停下，后面的步骤标 skip——
// 继续跑只会产生更多无关报错，把真正的原因埋掉。
func runDeploy(id string, env HostEnv, files []ConfigFile) {
	protocol := ""
	theDeployer.mu.Lock()
	if task := theDeployer.tasks[id]; task != nil {
		protocol = task.Protocol
	}
	theDeployer.mu.Unlock()

	setStep := func(key, state, output, cmd string) {
		theDeployer.mu.Lock()
		defer theDeployer.mu.Unlock()
		task := theDeployer.tasks[id]
		if task == nil {
			return
		}
		for i := range task.Steps {
			if task.Steps[i].Key != key {
				continue
			}
			task.Steps[i].State = state
			if cmd != "" {
				task.Steps[i].Cmd = cmd
			}
			if output != "" {
				task.Steps[i].Output = truncateOutput(output)
			}
			return
		}
	}
	fail := func(key, output, cmd string) {
		setStep(key, StepFailed, output, cmd)
		skipRest(id)
		finish(id, DeployFailed, output)
	}
	run := func(key string, cmd deployCommand) (string, bool) {
		setStep(key, StepRunning, "", cmd.show())
		out, err := runCommand(cmd.Args)
		if err != nil {
			if out == "" {
				out = err.Error()
			} else {
				out = out + "\n" + err.Error()
			}
			fail(key, out, cmd.show())
			return out, false
		}
		setStep(key, StepOK, out, cmd.show())
		return out, true
	}
	skip := func(key string, why string) {
		setStep(key, StepSkip, why, "")
	}

	// 1~3. 装包 / 编译 / 装 systemd 单元。已经装好的机器整段跳过，
	// 只重写配置并重启——改端口和改账号不该触发一次源码编译。
	if env.Reconfigure {
		for _, key := range []string{"check", "install", "deps", "source", "configure", "build", "installbin"} {
			skip(key, env.Binary+" is already installed, reconfiguring only")
		}
		if env.Systemd {
			skip("unit", "already installed")
		}
	} else if !installBackend(env, run, skip, fail) {
		return
	}

	// 4. 写配置
	if len(files) > 0 {
		written, err := writeBackendFiles(env, files)
		if err != nil {
			fail("config", err.Error(), "")
			return
		}
		setStep("config", StepOK, "wrote "+strings.Join(written, ", "), "")
	} else {
		skip("config", "no config generated")
	}
	if env.Backend != "accel-ppp" {
		if _, ok := run("load", deployCommand{Key: "load", Args: []string{"swanctl", "--load-all"}}); !ok {
			return
		}
	}

	// 5. 起服务
	if env.Systemd {
		reload := deployCommand{Args: []string{"systemctl", "daemon-reload"}}
		if _, ok := run("start", reload); ok {
			// enable --now 对已经 active 的服务不会重启：写完新配置必须显式 restart，
			// 否则页面显示「部署成功」但端口还是旧的
			boot := deployCommand{Args: []string{"systemctl", "enable", env.Service}}
			if _, ok := run("start", boot); ok {
				restart := deployCommand{Args: []string{"systemctl", "restart", env.Service}}
				if _, ok := run("start", restart); !ok {
					return
				}
			} else {
				return
			}
		} else {
			return
		}
	} else {
		skip("start", "no systemd on this host")
	}

	// 6. 网络：转发、SNAT、MSS 钳制。
	// 实机验证过：缺这一段时客户端能拨上、能拿到地址，但打不开网页——
	// PPP 接口 MTU 是 1396，Windows 按 1400 发包，1397~1400 的 TLS 包被静默丢弃；
	// 而且没有 MASQUERADE 时内网地址出不去。
	if env.Backend == "accel-ppp" {
		if cidr := poolCIDRFromFiles(files); cidr != "" {
			if _, err := writeBackendFiles(env, vpnNetworkFiles(cidr)); err != nil {
				fail("network", err.Error(), "")
				return
			}
			if env.Systemd {
				run("network", deployCommand{Args: []string{"systemctl", "daemon-reload"}})
				if _, ok := run("network", deployCommand{Args: []string{"systemctl", "enable", "--now", vpnNetUnitName}}); !ok {
					return
				}
				setStep("network", StepOK, "forwarding + SNAT "+cidr+" + MSS clamp applied at boot", "")
			} else {
				if _, ok := run("network", deployCommand{Args: []string{"/bin/sh", vpnNetScriptPath}}); !ok {
					return
				}
			}
		} else {
			skip("network", "no [ip-pool] in generated config")
		}
	}

	// 7. 校验：装完必须真的在听，否则前面全白做
	after := InspectBackend(protocol)
	switch {
	case after.Installed && after.Active:
		setStep("verify", StepOK, env.Binary+" is active (listening: "+listeningPorts()+")", "")
		finish(id, DeployOK, "")
	case after.Installed:
		fail("verify", env.Service+" is installed but not active: journalctl -u "+env.Service+" -n 50", "")
	default:
		fail("verify", env.Binary+" not found after install", "")
	}
}

// installBackend 装包或源码编译，并把 systemd 单元准备好。
// 返回 false 表示已经失败并写好原因，调用方直接收尾即可。
// 抽成函数是因为「已安装」时要整段跳过：内联在 runDeploy 里只能靠嵌套 if，
// 主流程会被埋掉。
func installBackend(env HostEnv,
	run func(string, deployCommand) (string, bool),
	skip func(string, string),
	fail func(string, string, string)) bool {

	havePkg := false
	if env.Pkg != "" {
		cmd := deployCommand{Key: "check", Args: []string{env.Pkg, "-qq", "-o", "Debug::NoLocking=1", "policy", env.Backend}}
		if out, ok := run("check", cmd); ok && strings.Contains(out, "Candidate:") && !strings.Contains(out, "Candidate: (none)") {
			havePkg = true
		}
	} else {
		skip("check", "no package manager found")
	}

	if havePkg {
		installer := deployCommand{Args: []string{env.Pkg, "install", "-y", env.Backend}}
		if env.Pkg == "apt-get" {
			installer.Args = []string{"apt-get", "install", "-y", "-o", "Dpkg::Options::=--force-confdef", env.Backend}
		}
		if _, ok := run("install", installer); !ok {
			return false
		}
		for _, key := range []string{"deps", "source", "configure", "build", "installbin"} {
			skip(key, "installed from package manager")
		}
	} else {
		skip("install", "not packaged, building from source")
		if env.Backend != "accel-ppp" {
			fail("deps", "automatic build is only implemented for accel-ppp; install strongSwan packages manually", "")
			return false
		}
		deps := deployCommand{Args: append(packageInstallArgs(env.Pkg), "cmake", "build-essential", "libssl-dev", "libpcre2-dev", "git")}
		deps.Key = "deps"
		if _, ok := run("deps", deps); !ok {
			return false
		}
		if _, err := os.Stat(filepath.Join(accelSourceDir, "CMakeLists.txt")); err != nil {
			clone := deployCommand{Key: "source", Args: []string{"git", "clone", "--depth", "1",
				"https://github.com/accel-ppp/accel-ppp.git", accelSourceDir}}
			if _, ok := run("source", clone); !ok {
				return false
			}
		} else {
			skip("source", "source already present at "+accelSourceDir)
		}
		configure := deployCommand{Key: "configure", Args: []string{"cmake", "-S", accelSourceDir,
			"-B", filepath.Join(accelSourceDir, "build"), "-DCMAKE_BUILD_TYPE=Release", "-DCMAKE_INSTALL_PREFIX=/usr"}}
		if _, ok := run("configure", configure); !ok {
			return false
		}
		build := deployCommand{Key: "build", Args: []string{"cmake", "--build", filepath.Join(accelSourceDir, "build"),
			"-j", fmt.Sprint(runtime.NumCPU())}}
		if _, ok := run("build", build); !ok {
			return false
		}
		install := deployCommand{Key: "installbin", Args: []string{"cmake", "--install", filepath.Join(accelSourceDir, "build")}}
		if _, ok := run("installbin", install); !ok {
			return false
		}
	}

	if env.Systemd {
		unitPath := filepath.Join(accelSourceDir, "contrib", "accel-ppp.service")
		if env.Backend == "accel-ppp" && !havePkg {
			if _, err := os.Stat(unitPath); err != nil {
				// 上游某几个版本里 contrib 不带 systemd 单元，没有就自己写一份，
				// 否则编完了也没有东西能启
				if err := writeDefaultUnit(env); err != nil {
					fail("unit", err.Error(), "")
					return false
				}
				unit := deployCommand{Key: "unit", Args: []string{"systemctl", "daemon-reload"}}
				run("unit", unit)
			} else {
				unit := deployCommand{Key: "unit", Args: []string{"install", "-m644", unitPath, "/etc/systemd/system/"}}
				if _, ok := run("unit", unit); !ok {
					return false
				}
			}
		} else {
			skip("unit", "unit ships with the package")
		}
	}
	return true
}

// writeDefaultUnit 在上游没提供单元文件时写一份最小可用的。
// ExecStart 必须带 -c 指向配置路径，否则 accel-pppd 起来就退。
func writeDefaultUnit(env HostEnv) error {
	path := "/etc/systemd/system/" + env.Service + ".service"
	body := "[Unit]\nDescription=" + env.Backend + " VPN server\nAfter=network-online.target\nWants=network-online.target\n\n" +
		"[Service]\nType=simple\nExecStart=" + env.Binary + " -c " + env.ConfPath + "\n" +
		"ExecReload=/bin/kill -HUP $MAINPID\nRestart=always\nRestartSec=3\n" +
		"LimitNOFILE=65536\nLimitCORE=0\n\n[Install]\nWantedBy=multi-user.target\n"
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(body), 0644)
}

// packageInstallArgs 拼出装包命令的前半段（到包名之前）
func packageInstallArgs(pkg string) []string {
	if pkg == "" {
		// 没有包管理器时仍然尝试 apt-get：容器里常把 apt-get 裁掉但保留 dpkg，
		// 直接失败比猜一个不存在的管理器更清楚
		pkg = "apt-get"
	}
	return []string{pkg, "install", "-y"}
}

// writeBackendConf 把配置写到守护进程的路径。
// 原文件先备份成 .bak：用户可能已经手工调过，覆盖后要能找回来。
// listeningPorts 列出本机守护进程真正在听的 VPN 端口，写进 verify 那一步。
// 「服务是 active 但没在听」是这类守护进程最常见的假成功。
// 输出带上进程名：500/4500 平时是 strongSwan 的 charon 在听，只写端口会让人
// 以为 IKEv2 也归 accel-pppd 管（accel-pppd 根本不做 IKEv2）。
func listeningPorts() string {
	out, err := runCommand([]string{"sh", "-c", "ss -lntup 2>/dev/null | tail -n +2 | awk '{print $1\"\\t\"$5\"\\t\"$7}'"})
	if err != nil || strings.TrimSpace(out) == "" {
		return "unknown"
	}
	var keep []string
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		fields := strings.Split(l, "\t")
		if len(fields) < 2 {
			continue
		}
		proto, addr := strings.TrimSpace(fields[0]), strings.TrimSpace(fields[1])
		proc := ""
		if len(fields) > 2 {
			proc = strings.TrimSpace(fields[2])
		}
		owner := ""
		switch {
		case strings.Contains(proc, "accel-pppd"):
			owner = "accel-pppd"
		case strings.Contains(proc, "charon"):
			owner = "charon"
		case strings.Contains(proc, "swanctl"):
			owner = "strongswan"
		default:
			continue
		}
		matched := false
		for _, p := range []string{":1723", ":1701", ":500", ":4500", ":1443", ":443"} {
			if strings.HasSuffix(addr, p) {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		keep = append(keep, proto+"/"+addr+" ("+owner+")")
	}
	if len(keep) == 0 {
		return "no vpn port listening"
	}
	return strings.Join(keep, ", ")
}

// writeBackendFiles 把配置、账号表、上报脚本一起落盘。
// 只写主配置是不够的：账号在独立的 chap-secrets 文件里，不落盘客户端一律认证失败。
func writeBackendFiles(env HostEnv, files []ConfigFile) ([]string, error) {
	written := make([]string, 0, len(files))
	for _, f := range files {
		if strings.TrimSpace(f.Path) == "" || f.Content == "" {
			continue
		}
		if err := writeOneFile(f, env); err != nil {
			return written, err
		}
		written = append(written, f.Path)
	}
	if len(written) == 0 {
		return written, errors.New("no config path for " + env.Backend)
	}
	return written, nil
}

// writeOneFile 写单个文件：目录先建好，已有文件备份成 .bak，
// 账号表与脚本按 0600/0755 落盘。
func writeOneFile(f ConfigFile, env HostEnv) error {
	if err := os.MkdirAll(filepath.Dir(f.Path), 0755); err != nil {
		return err
	}
	if old, err := os.ReadFile(f.Path); err == nil {
		if err := os.WriteFile(f.Path+".bak", old, 0600); err != nil {
			return fmt.Errorf("backup %s failed: %w", f.Path, err)
		}
	}
	mode := os.FileMode(0644)
	if f.Path != env.ConfPath {
		// 账号表带密码；脚本要可执行
		mode = 0600
		if strings.HasPrefix(f.Path, "/usr/local/bin/") {
			mode = 0755
		}
	}
	if err := os.WriteFile(f.Path, []byte(f.Content), mode); err != nil {
		return fmt.Errorf("write %s failed: %w", f.Path, err)
	}
	return nil
}

func writeBackendConfLegacy(env HostEnv, conf string) error {
	if env.ConfPath == "" {
		return errors.New("no config path for " + env.Backend)
	}
	if err := os.MkdirAll(filepath.Dir(env.ConfPath), 0755); err != nil {
		return err
	}
	if old, err := os.ReadFile(env.ConfPath); err == nil {
		if err := os.WriteFile(env.ConfPath+".bak", old, 0600); err != nil {
			return fmt.Errorf("backup %s failed: %w", env.ConfPath, err)
		}
	}
	if err := os.WriteFile(env.ConfPath, []byte(conf), 0644); err != nil {
		return fmt.Errorf("write %s failed: %w", env.ConfPath, err)
	}
	return nil
}

// runCommand 执行一条命令，带超时。编译在慢机器上可能超过十分钟，
// 所以给足 30 分钟，但不留无限等待的口子。
// 抽成变量是为了让用例能替换掉：部署会真的调 systemctl / apt-get，
// 单测里不能执行这些命令。
var runCommand = func(args []string) (string, error) {
	if len(args) == 0 {
		return "", errors.New("empty command")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Env = append(os.Environ(), "DEBIAN_FRONTEND=noninteractive", "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// skipRest 把还没跑的步骤标成 skip
func skipRest(id string) {
	theDeployer.mu.Lock()
	defer theDeployer.mu.Unlock()
	task := theDeployer.tasks[id]
	if task == nil {
		return
	}
	for i := range task.Steps {
		if task.Steps[i].State == StepPending {
			task.Steps[i].State = StepSkip
		}
	}
}

// finish 收尾：写最终状态并释放该协议的占用
func finish(id, state, errText string) {
	theDeployer.mu.Lock()
	defer theDeployer.mu.Unlock()
	task := theDeployer.tasks[id]
	if task == nil {
		return
	}
	task.State = state
	task.Err = errText
	delete(theDeployer.running, task.Protocol)
}

// truncateOutput 只留尾部：编译错误的关键信息在最后几十行
func truncateOutput(out string) string {
	out = strings.TrimSpace(out)
	if len(out) <= deployStepOutputLimit {
		return out
	}
	return "..." + out[len(out)-deployStepOutputLimit:]
}
