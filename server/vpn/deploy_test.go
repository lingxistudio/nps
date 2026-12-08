package vpn

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// stubEnv 把探针换成给定答案，跑完自动还原。
// 用例要覆盖「非 Linux / 非 root / 没有 systemd」这些分支，
// 而本机只有一种真实情况，只能靠注入。
func stubEnv(t *testing.T, goos string, exists, root, systemd, active bool, pkg string) {
	t.Helper()
	oldOS, oldExists, oldRoot, oldSystemd, oldPkg, oldActive := hostOS, fileExists, isRoot, hasSystemd, packageManager, serviceActive
	hostOS = func() string { return goos }
	fileExists = func(string) bool { return exists }
	isRoot = func() bool { return root }
	hasSystemd = func() bool { return systemd }
	packageManager = func() string { return pkg }
	serviceActive = func(string) bool { return active }
	t.Cleanup(func() {
		hostOS, fileExists, isRoot, hasSystemd, packageManager, serviceActive = oldOS, oldExists, oldRoot, oldSystemd, oldPkg, oldActive
	})
}

// 前置条件不满足时必须给出具体原因，而不是让用户跑一遍命令再读英文报错
func TestInspectBackendBlocksReason(t *testing.T) {
	cases := []struct {
		name    string
		exists  bool
		root    bool
		systemd bool
		want    string
	}{
		{"装了但没 root", true, false, true, EnvNotRoot},
		{"root 但没有 systemd", true, true, false, EnvNoSystemd},
		{"没装但条件齐备", false, true, true, EnvOK},
	}
	for _, c := range cases {
		stubEnv(t, "linux", c.exists, c.root, c.systemd, false, "apt-get")
		got := InspectBackend("sstp")
		if got.Block != c.want {
			t.Fatalf("%s: Block=%q, 期望 %q", c.name, got.Block, c.want)
		}
	}
}

// 非 Linux 必须最先判掉：Windows 上就算有 root 也没有 accel-pppd 可装
func TestInspectBackendRejectsNonLinuxFirst(t *testing.T) {
	stubEnv(t, "windows", false, true, true, false, "apt-get")
	got := InspectBackend("sstp")
	if got.Block != EnvNotLinux {
		t.Fatalf("非 Linux 上应先报平台，得到 %q", got.Block)
	}
}

// SOCKS5 没有外部守护进程，不该出现「一键部署」入口
func TestInspectBackendNoBackendForSocks5(t *testing.T) {
	stubEnv(t, "linux", false, true, true, false, "apt-get")
	got := InspectBackend("socks5")
	if got.Block != EnvNoBackend {
		t.Fatalf("SOCKS5 不该有后端，得到 Block=%q", got.Block)
	}
}

// 装好且已在跑时，页面要能显示「已就绪」而不是再给一次部署按钮
func TestInspectBackendReportsReady(t *testing.T) {
	stubEnv(t, "linux", true, true, true, true, "apt-get")
	got := InspectBackend("sstp")
	if !got.Deployable() || !got.Installed || !got.Active {
		t.Fatalf("已装且在跑时应为可部署/已安装/运行中，得到 %+v", got)
	}
	if got.Backend != "accel-ppp" || got.Binary != "/usr/sbin/accel-pppd" {
		t.Fatalf("后端信息不对: %+v", got)
	}
}

// StartDeploy 的前置门禁要是硬的：不满足就立刻返回带机器码的错误，不起 goroutine
func TestStartDeployBlockedReturnsTypedError(t *testing.T) {
	stubEnv(t, "linux", false, false, true, false, "apt-get")
	_, err := StartDeploy("sstp", []ConfigFile{{Path: accelConfPath, Content: "conf"}})
	var blocked *EnvBlockedError
	if !errors.As(err, &blocked) {
		t.Fatalf("期望 EnvBlockedError，得到 %v", err)
	}
	if blocked.Protocol != "sstp" || blocked.Block != EnvNotRoot {
		t.Fatalf("错误里要带协议与原因，得到 %+v", blocked)
	}
}

// 已经装好在跑时不该再触发一次 apt-get / cmake，但必须允许改配置。
// 真实场景就是这台服务器：accel-ppp 早就装好，用户要改端口/账号/协议。
// 旧实现直接回一句 "already installed and running"，等于装好之后后台再也改不动。
func TestStartDeployOnInstalledHostReconfigures(t *testing.T) {
	stubEnv(t, "linux", true, true, true, true, "apt-get")
	stubDeployRun(t)

	task, err := StartDeploy("sstp", []ConfigFile{{Path: accelConfPath, Content: "conf"}})
	if err != nil {
		t.Fatalf("已安装时应当允许重新配置，得到 %v", err)
	}
	waitDeploy(t, task.ID)

	got, ok := DeployStatus(task.ID)
	if !ok {
		t.Fatal("任务应当可查")
	}
	// 装包与编译这一段必须整段跳过
	for _, key := range []string{"install", "deps", "source", "configure", "build", "installbin"} {
		st := stepState(got.Steps, key)
		if st != StepSkip && st != "" {
			t.Fatalf("%s 在已安装的机器上应当是 skip，得到 %q", key, st)
		}
	}
	// 配置与启动必须真的发生
	if st := stepState(got.Steps, "config"); st != StepOK {
		t.Fatalf("应当重写配置，config 状态是 %q：%+v", st, got.Steps)
	}
	if st := stepState(got.Steps, "start"); st != StepOK {
		t.Fatalf("应当重启服务，start 状态是 %q", st)
	}
}

// 步骤清单在已安装的机器上不该列出装包/编译那几步：
// 列出来又永远 skip，只会让用户以为哪里出错了
func TestBuildDeployStepsSkipsInstallWhenReconfiguring(t *testing.T) {
	steps := buildDeploySteps(HostEnv{Backend: "accel-ppp", Systemd: true, Installed: true, Reconfigure: true})
	for _, s := range steps {
		switch s.Key {
		case "install", "deps", "source", "configure", "build", "installbin":
			t.Fatalf("已安装时不该出现 %q 步骤：%+v", s.Key, steps)
		}
	}
	var keys []string
	for _, s := range steps {
		keys = append(keys, s.Key)
	}
	joined := strings.Join(keys, ",")
	for _, want := range []string{"check", "config", "start", "verify"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("已安装时仍应保留 %q：%s", want, joined)
		}
	}
}

// 步骤清单要随环境变化：没有 systemd 就不该出现 unit / start 两步，
// 否则页面上会一直挂两个永远跑不到的 pending
func TestBuildDeployStepsHonoursEnv(t *testing.T) {
	withSystemd := buildDeploySteps(HostEnv{Backend: "accel-ppp", Systemd: true})
	keys := make([]string, 0, len(withSystemd))
	for _, s := range withSystemd {
		keys = append(keys, s.Key)
	}
	joined := strings.Join(keys, ",")
	for _, want := range []string{"unit", "config", "start", "verify"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("有 systemd 时步骤里应有 %q，实际 %s", want, joined)
		}
	}
	without := buildDeploySteps(HostEnv{Backend: "accel-ppp", Systemd: false})
	for _, s := range without {
		if s.Key == "unit" || s.Key == "start" {
			t.Fatalf("没有 systemd 时不该有 %q 步骤", s.Key)
		}
	}
	// strongSwan 的配置要靠 swanctl --load-all 才生效
	var hasLoad bool
	for _, s := range buildDeploySteps(HostEnv{Backend: "strongswan", Systemd: true}) {
		if s.Key == "load" {
			hasLoad = true
		}
	}
	if !hasLoad {
		t.Fatal("strongSwan 步骤里应有 load（swanctl --load-all）")
	}
}

// 编译输出可能上千行，只留尾部
func TestTruncateOutputKeepsTail(t *testing.T) {
	long := strings.Repeat("x", deployStepOutputLimit) + "TAIL"
	got := truncateOutput(long)
	if !strings.HasSuffix(got, "TAIL") {
		t.Fatal("截断必须保留尾部，编译错误的关键信息在那里")
	}
	if len(got) > deployStepOutputLimit+3 {
		t.Fatalf("截断后长度 %d 超出上限", len(got))
	}
	if truncateOutput("  short  ") != "short" {
		t.Fatal("短输出只去空白")
	}
}

// 覆盖配置前先备份：用户可能已经手工调过那份文件
func TestWriteBackendConfBacksUp(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "accel-ppp.conf")
	if err := os.WriteFile(target, []byte("OLD"), 0644); err != nil {
		t.Fatal(err)
	}
	env := HostEnv{Backend: "accel-ppp", ConfPath: target}
	if _, err := writeBackendFiles(env, []ConfigFile{{Path: env.ConfPath, Content: "NEW"}}); err != nil {
		t.Fatalf("写配置失败: %v", err)
	}
	got, _ := os.ReadFile(target)
	if string(got) != "NEW" {
		t.Fatalf("配置未写入，实际 %q", got)
	}
	bak, err := os.ReadFile(target + ".bak")
	if err != nil {
		t.Fatalf("原文件应备份成 .bak: %v", err)
	}
	if string(bak) != "OLD" {
		t.Fatalf("备份内容错误，得到 %q", bak)
	}
}

// 包管理器缺失时要退到 apt-get 而不是拼出一条空命令
func TestPackageInstallArgsFallback(t *testing.T) {
	got := strings.Join(packageInstallArgs(""), " ")
	if !strings.HasPrefix(got, "apt-get install -y") {
		t.Fatalf("没有包管理器时应回落到 apt-get，得到 %q", got)
	}
	if got := strings.Join(packageInstallArgs("dnf"), " "); !strings.HasPrefix(got, "dnf install -y") {
		t.Fatalf("应使用给定的包管理器，得到 %q", got)
	}
}

// stepState 取某一步的状态，没有这一步时返回空串
func stepState(steps []DeployStep, key string) string {
	for _, s := range steps {
		if s.Key == key {
			return s.State
		}
	}
	return ""
}

// stubDeployRun 把真正执行命令的地方换成空实现：
// 用例只在 Windows 上跑，不能真去调 systemctl / apt-get。
func stubDeployRun(t *testing.T) {
	t.Helper()
	old := runCommand
	runCommand = func(args []string) (string, error) {
		return "stubbed: " + strings.Join(args, " "), nil
	}
	t.Cleanup(func() { runCommand = old })
}

// waitDeploy 等后台部署任务结束（成功或失败都算结束）
func waitDeploy(t *testing.T, id string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		got, ok := DeployStatus(id)
		if ok && got.State != DeployRunning {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("部署任务 %s 没有在 5 秒内结束", id)
}
