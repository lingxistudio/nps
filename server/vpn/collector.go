package vpn

// 在线客户端采集。
//
// 早前是让 accel-ppp 在会话上下线时跑脚本、把结果 POST 回 nps。实机验证这条路走不通：
// accel-ppp 传给 ip-up 的环境变量只有 PEERNAME / CALLING_SID / CALLED_SID，
// 没有 IFNAME、没有分配地址（脚本按 USER/IFNAME/IP 取值全是空的，后台永远是 0 个在线）；
// 而且 ip-up 只能写在 [ppp] 全局段，写进 [pptp] 会被静默忽略，一份配置带多个协议时
// 根本区分不出协议名。
//
// 现在改成主动采集：
//   - 会话、协议名、账号、地址取自 accel-cmd show sessions；
//   - 流量取自 /sys/class/net/<ifname>/statistics（nps 与 accel-pppd 同机，直接读文件）。
//
// 采集结果喂给 SessionStore，页面与 /api/v1/vpn/sessions 的形状都不用变。

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/astaxie/beego/logs"
)

const (
	// accelCLIDefaultPassword 是一键部署写进 [cli] 段的密码。
	// 只监听 127.0.0.1，且 accel-cmd 要求同机执行，因此不做随机化——
	// 随机密码会让「改了配置但没重新部署」时采集直接失效。
	accelCLIDefaultPassword = "nps-local-cli"
	accelCLIDefaultAddr     = "127.0.0.1:2001"
	// accelCollectInterval 是采集间隔。10 秒足够让页面看起来是实时的，
	// 又不会让上千会话的机器反复 fork accel-cmd。
	accelCollectInterval = 10 * time.Second
)

// accelCLI 是采集会话所需的本机管理接口信息
type accelCLI struct {
	Bin      string
	Host     string
	Port     string
	Password string
}

// parseAccelCLI 从 accel-pppd 配置文件里读出 [cli] 段的地址与密码。
// 从配置文件读、而不是在 nps 里另存一份：一键部署、手工改配置、换端口三种情况下
// 这里永远是实际生效的那份。
func parseAccelCLI(conf string) (accelCLI, bool) {
	cli := accelCLI{Bin: "accel-cmd", Host: "127.0.0.1", Port: "2001"}
	inCLI := false
	for _, raw := range strings.Split(conf, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			inCLI = strings.EqualFold(strings.Trim(line, "[]"), "cli")
			continue
		}
		if !inCLI {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.TrimSpace(value)
		switch key {
		case "tcp":
			if host, port, err := splitHostPortLoose(value); err == nil {
				cli.Host, cli.Port = host, port
			}
		case "password":
			cli.Password = value
		}
	}
	// 没有密码就是没配 [cli]：accel-cmd 连不上，采集直接放弃
	return cli, cli.Password != ""
}

// splitHostPortLoose 拆 "地址:端口"，允许写成 "0.0.0.0:2001" 或纯端口
func splitHostPortLoose(value string) (string, string, error) {
	idx := strings.LastIndex(value, ":")
	if idx < 0 {
		if _, err := strconv.Atoi(value); err != nil {
			return "", "", err
		}
		return "127.0.0.1", value, nil
	}
	host := strings.Trim(value[:idx], "[]")
	port := value[idx+1:]
	if host == "" || host == "0.0.0.0" || host == "::" {
		// 监听在全部地址时本地采集走回环
		host = "127.0.0.1"
	}
	if _, err := strconv.Atoi(port); err != nil {
		return "", "", err
	}
	return host, port, nil
}

// accelSession 是 accel-cmd show sessions 表格里的一行
type accelSession struct {
	Ifname    string
	User      string
	CallingID string
	IP        string
	Type      string
	State     string
}

// parseAccelSessions 解析 show sessions 的表格。
// 表头与分隔线的形状随版本有差异，所以按「有 8 列且首列是 ppp 接口」来认数据行，
// 不依赖列宽：ifname | username | calling-sid | ip | type | comp | state | uptime
func parseAccelSessions(out string) []accelSession {
	var list []accelSession
	for _, raw := range strings.Split(out, "\n") {
		if !strings.Contains(raw, "|") {
			continue
		}
		parts := strings.Split(raw, "|")
		if len(parts) < 8 {
			continue
		}
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		if !strings.HasPrefix(parts[0], "ppp") {
			continue
		}
		list = append(list, accelSession{
			Ifname:    parts[0],
			User:      parts[1],
			CallingID: parts[2],
			IP:        parts[3],
			Type:      parts[4],
			State:     parts[6],
		})
	}
	return list
}

// collector 定时把 accel-ppp 的会话同步进 SessionStore
type collector struct {
	confPath string
	every    time.Duration
	sysfs    string
	sessions *SessionStore
	// run 抽出来是为了测：真机上跑 accel-cmd，测试里换成固定输出
	run func(accelCLI) (string, error)

	mu      sync.Mutex
	cli     accelCLI
	haveCLI bool
	known   map[string]SessionReport
	lastErr string
	lastOK  int64
}

var (
	theCollector  *collector
	collectorOnce sync.Once
)

// StartCollector 起后台采集。重复调用只生效一次。
func StartCollector() {
	collectorOnce.Do(func() {
		theCollector = newCollector(accelConfPath, accelCollectInterval, "/sys/class/net", GetSessions())
		go theCollector.loop()
	})
}

func newCollector(confPath string, every time.Duration, sysfs string, sessions *SessionStore) *collector {
	if every <= 0 {
		every = accelCollectInterval
	}
	return &collector{
		confPath: confPath,
		every:    every,
		sysfs:    sysfs,
		sessions: sessions,
		known:    make(map[string]SessionReport),
		run:      runAccelCmd,
	}
}

// CollectorStatus 返回采集是否正常，供页面说明「为什么在线列表是空的」
func CollectorStatus() (ok bool, errText string, lastOK int64) {
	if theCollector == nil {
		return false, "collector not started", 0
	}
	theCollector.mu.Lock()
	defer theCollector.mu.Unlock()
	return theCollector.lastErr == "", theCollector.lastErr, theCollector.lastOK
}

func (c *collector) loop() {
	ticker := time.NewTicker(c.every)
	defer ticker.Stop()
	for {
		c.Poll()
		<-ticker.C
	}
}

// Poll 采集一轮。accel 没装、没配 [cli]、进程没起时都不算错误终止，只是记下原因。
func (c *collector) Poll() {
	cli, ok := c.currentCLI()
	if !ok {
		c.setErr("accel-ppp 未配置 [cli] 管理接口（一键部署会自动写入），无法采集会话")
		return
	}
	out, err := c.run(cli)
	if err != nil {
		// 一键部署会重写配置（连带 [cli] 密码），缓存的凭据随即失效。
		// 不在这里清掉缓存，之后每一轮都用坏密码重试，页面永远是 0 个在线。
		c.mu.Lock()
		c.haveCLI = false
		c.mu.Unlock()
		c.setErr("执行 accel-cmd 失败：" + err.Error())
		return
	}
	list := parseAccelSessions(out)

	c.mu.Lock()
	seen := make(map[string]bool, len(list))
	reports := make([]SessionReport, 0, len(list)+2)
	for _, s := range list {
		if s.State != "" && !strings.EqualFold(s.State, "active") {
			continue
		}
		if s.User == "" {
			continue
		}
		rx, tx := c.flow(s.Ifname)
		rep := SessionReport{
			Key:      s.Ifname,
			Protocol: strings.ToLower(s.Type),
			User:     s.User,
			ClientIP: s.CallingID,
			VpnIP:    s.IP,
			RxBytes:  rx,
			TxBytes:  tx,
		}
		reports = append(reports, rep)
		seen[s.Ifname] = true
		c.known[s.Ifname] = rep
	}
	// 上一轮还在、这一轮不见了：补一条 closed，让 SessionStore 把这段流量并进账号累计。
	// 用最后一次采到的字节数结算，接口消失后 sysfs 就读不到了。
	for key, rep := range c.known {
		if seen[key] {
			continue
		}
		rep.Closed = true
		reports = append(reports, rep)
		delete(c.known, key)
	}
	c.lastErr = ""
	c.lastOK = time.Now().Unix()
	c.mu.Unlock()

	c.sessions.Report(reports)
}

// currentCLI 每次都重新读配置：一键部署可能在我们启动之后才写入 [cli]
func (c *collector) currentCLI() (accelCLI, bool) {
	c.mu.Lock()
	cli, ok := c.cli, c.haveCLI
	c.mu.Unlock()
	if ok {
		return cli, true
	}
	raw, err := os.ReadFile(c.confPath)
	if err != nil {
		return accelCLI{}, false
	}
	cli, ok = parseAccelCLI(string(raw))
	if !ok {
		return accelCLI{}, false
	}
	c.mu.Lock()
	c.cli, c.haveCLI = cli, true
	c.mu.Unlock()
	return cli, true
}

// flow 读接口计数。/sys 里 rx 是「服务端收到的」= 客户端上行，与页面口径一致。
func (c *collector) flow(ifname string) (rx, tx int64) {
	rx = readSysfsInt(c.sysfs + "/" + ifname + "/statistics/rx_bytes")
	tx = readSysfsInt(c.sysfs + "/" + ifname + "/statistics/tx_bytes")
	return
}

func readSysfsInt(path string) int64 {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	v, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	if err != nil || v < 0 {
		return 0
	}
	return v
}

func (c *collector) setErr(msg string) {
	c.mu.Lock()
	first := c.lastErr != msg
	c.lastErr = msg
	c.mu.Unlock()
	// 同样的原因只记一次，否则每 10 秒刷一行日志
	if first {
		logs.Warn("[VPN] session collector: %s", msg)
	}
}

// runAccelCmd 调 accel-cmd 取会话表。用 LookPath 兜底：源码编译安装落在 /usr/sbin，
// 发行版包落在 /usr/bin，两种都遇到过。
func runAccelCmd(cli accelCLI) (string, error) {
	bin := cli.Bin
	if bin == "" {
		bin = "accel-cmd"
	}
	if _, err := exec.LookPath(bin); err != nil {
		for _, candidate := range []string{"/usr/bin/accel-cmd", "/usr/sbin/accel-cmd", "/usr/local/bin/accel-cmd"} {
			if st, statErr := os.Stat(candidate); statErr == nil && !st.IsDir() {
				bin = candidate
				break
			}
		}
	}
	cmd := exec.Command(bin, "-H", cli.Host, "-p", cli.Port, "-P", cli.Password, "show", "sessions")
	out, err := cmd.Output()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok && len(exitErr.Stderr) > 0 {
			return "", &accelCmdError{msg: strings.TrimSpace(string(exitErr.Stderr))}
		}
		return "", err
	}
	return string(out), nil
}

type accelCmdError struct{ msg string }

func (e *accelCmdError) Error() string { return e.msg }
