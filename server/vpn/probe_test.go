package vpn

// 直连模式的用例：nps 不碰数据面，公网端口由守护进程自己占。
// 这条路是「不需要边界机」的关键——单机部署时这台服务器自己就是出口。

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/astaxie/beego"
)

// 探测必须能区分「有进程在听」和「没人听」，
// 这正是客户端只说「VPN 隧道失败」时唯一缺的那个信息。
func TestProbeBackendTCP(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer l.Close()
	addr := l.Addr().String()

	if got := ProbeBackend("tcp", addr); !got.OK || got.Code != ProbeOK {
		t.Fatalf("listening port should probe ok: %+v", got)
	}

	closed := "127.0.0.1:" + strconv.Itoa(freePort(t, "tcp"))
	if got := ProbeBackend("tcp", closed); got.OK || got.Code != ProbeRefused {
		t.Fatalf("closed port should be refused: %+v", got)
	}
	if got := ProbeBackend("tcp", "127.0.0.1"); got.Code != ProbeBadAddr {
		t.Fatalf("host without port should be bad addr: %+v", got)
	}
}

// 探测不通时页面那句话必须有下文：Cmd 是能直接复制执行的查占用命令。
// 而且它会被原样渲染到中英文两个界面上，只能是纯命令，夹中文就会在英文界面露出来。
func TestProbeFailureCarriesExecutableCommand(t *testing.T) {
	cases := []struct {
		name string
		got  ProbeResult
		want bool // 是否应该带命令
	}{
		{"tcp refused", ProbeBackend("tcp", "127.0.0.1:"+strconv.Itoa(freePort(t, "tcp"))), true},
		{"tcp listening", ProbeBackend("tcp", mustListenTCP(t)), false},
	}
	for _, c := range cases {
		if c.want && c.got.Cmd == "" {
			t.Errorf("%s: 探测结论 %q 却没有给出查占用命令，页面上会是一句没有下文的话", c.name, c.got.Code)
		}
		if !c.want && c.got.Cmd != "" {
			t.Errorf("%s: 已经确认有进程在听，不该再让人去查占用: %q", c.name, c.got.Cmd)
		}
		for _, r := range c.got.Cmd {
			if unicode.Is(unicode.Han, r) {
				t.Errorf("%s: Cmd 会被渲染到英文界面，不能含中文: %q", c.name, c.got.Cmd)
				break
			}
		}
	}
}

// UDP 判为「已绑定」时不该再让人查占用——已经确定有人绑着了
func TestUDPPBoundHasNoCommand(t *testing.T) {
	if _, known := udpBoundLocal(0); !known {
		t.Skip("udp bind enumeration is not available on this platform")
	}
	c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen udp: %v", err)
	}
	defer c.Close()
	// 缓存必须在绑定之后清：上面查 known 时已经把 netstat 结果缓存了，
	// 不清的话探测会读到「还没绑定」的那张表，把已绑定误报成 udpfree。
	resetUDPBindingCache()
	defer resetUDPBindingCache()

	got := ProbeBackend("udp", c.LocalAddr().String())
	if got.Code != ProbeUDPBound {
		t.Fatalf("want udpbound, got %+v", got)
	}
	if got.Cmd != "" {
		t.Errorf("udpbound already answered the question, cmd should be empty: %q", got.Cmd)
	}
}

func mustListenTCP(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l.Addr().String()
}

// resetUDPBindingCache 清掉 Windows 上的 netstat 缓存。
// 用例之间会反复 bind/close 端口，缓存留着会读到上一次的表。
func resetUDPBindingCache() {
	udpTableMu.Lock()
	udpTablePorts = nil
	udpTableAt = time.Time{}
	udpTableMu.Unlock()
}

// UDP 不能慌报 OK，但也不能一句「探不出来」把 IKEv2 / L2TP 的排查堵死。
// 本机端口有一个确定答案：有没有进程绑定它。
func TestProbeBackendUDPBinding(t *testing.T) {
	resetUDPBindingCache()
	defer resetUDPBindingCache()

	// 绑一个真实 UDP 端口，探测必须说「有进程绑定」
	c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen udp: %v", err)
	}
	addr := c.LocalAddr().String()
	defer c.Close()

	bound := ProbeBackend("udp", addr)
	if _, known := udpBoundLocal(0); !known {
		// 这个平台连枚举都做不到（既没有 /proc 也没有 netstat），
		// 那就要保证不编结论：码必须落在三种已知取值里，且带一句能照做的话。
		for _, got := range []ProbeResult{bound} {
			switch got.Code {
			case ProbeUDPBound, ProbeUDPFree, ProbeNoUDP:
			default:
				t.Fatalf("unexpected udp code: %+v", got)
			}
			if got.Detail == "" {
				t.Errorf("udp probe must explain itself: %+v", got)
			}
		}
		t.Skip("platform cannot enumerate udp binds")
	}
	if bound.Code != ProbeUDPBound || !bound.OK {
		t.Fatalf("bound udp port should be detected: %+v", bound)
	}

	// 关掉之后再探，结论必须翻转
	free := "127.0.0.1:" + strconv.Itoa(freePort(t, "udp"))
	resetUDPBindingCache()
	after := ProbeBackend("udp", free)
	if after.OK || after.Code != ProbeUDPFree {
		t.Fatalf("free udp port should be reported free: %+v", after)
	}
}

// /proc/net/udp 的解析：认端口，不认 IP 与大小写
func TestProcNetUDPHasPort(t *testing.T) {
	body := "   sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode ref pointer drops\n" +
		"    0: 00000000:0035 00000000:0000 07 00000000:00000000 00:00000000 00000000   102        0 12345 2 0000000000000000 0\n" +
		"    1: 0100007F:01F4 00000000:0000 07 00000000:00000000 00:00000000 00000000     0        0 12346 2 0000000000000000 0\n"
	if !procNetUDPHasPort(body, 53) {
		t.Error("port 53 (0035) should be found")
	}
	if !procNetUDPHasPort(body, 500) {
		t.Error("port 500 (01F4) should be found on 127.0.0.1")
	}
	if procNetUDPHasPort(body, 4500) {
		t.Error("port 4500 should not be found")
	}
}

// netstat 的解析：协议名固定是 UDP，地址可能是 0.0.0.0:500 或 [::]:500
func TestParseNetstatUDPPorts(t *testing.T) {
	body := "Active Connections\r\n" +
		"\r\n" +
		"  Proto  Local Address          Foreign Address        State           PID\r\n" +
		"  UDP    0.0.0.0:53             *:*                                    4308\r\n" +
		"  UDP    0.0.0.0:500            *:*                                    4300\r\n" +
		"  UDP    [::]:4500              *:*                                    4300\r\n" +
		"  TCP    0.0.0.0:22             0.0.0.0:0              LISTENING       1180\r\n"
	got := parseNetstatUDPPorts(body)
	for _, want := range []int{53, 500, 4500} {
		if !got[want] {
			t.Errorf("port %d should be parsed out of netstat", want)
		}
	}
	if got[22] {
		t.Error("tcp rows must not be counted as udp binds")
	}
	if len(got) != 3 {
		t.Errorf("want 3 udp ports, got %d: %v", len(got), got)
	}
}

// IKEv2 只有 UDP 端口：入口改成别的端口而守护进程仍停在 500 时，
// 结论必须是「端口对不上」，不能是「守护进程没启动」。
func TestProbeDirectUDPDetectsPortMismatch(t *testing.T) {
	if _, known := udpBoundLocal(0); !known {
		t.Skip("udp bind enumeration is not available on this platform")
	}
	bound, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen udp: %v", err)
	}
	defer bound.Close()
	defaultPort := bound.LocalAddr().(*net.UDPAddr).Port

	entryPort := freePort(t, "udp")
	resetUDPBindingCache()
	defer resetUDPBindingCache()

	proto := Protocol{Name: "ikev2", Ports: []Port{{Proto: "udp", Port: defaultPort}}}
	got := ProbeEntry(proto, RelayService{
		Protocol: "ikev2",
		Mode:     ModeDirect,
		Ports:    []RelayPort{{Proto: "udp", Port: entryPort}},
	})
	if len(got) != 1 {
		t.Fatalf("want 1 probe, got %d", len(got))
	}
	if got[0].Code != ProbePortMismatch {
		t.Fatalf("want portmismatch, got %+v", got[0])
	}
	if want := "127.0.0.1:" + strconv.Itoa(defaultPort); got[0].Target != want {
		t.Errorf("mismatch probe should point at the real port %q, got %q", want, got[0].Target)
	}
}

// 直连时探测的地址是本机回环上的端口，而不是中继的转发目标
func TestProbeEntryDirectUsesLoopback(t *testing.T) {
	port := freePort(t, "tcp")
	got := ProbeEntry(mustLookup(t, "sstp"), RelayService{
		Protocol: "sstp",
		Mode:     ModeDirect,
		Ports:    []RelayPort{{Proto: "tcp", Port: port, Target: "10.0.0.1:443"}},
	})
	if len(got) != 1 {
		t.Fatalf("want 1 probe, got %d", len(got))
	}
	// 老配置里残留的 target 在直连模式下必须被忽略
	if want := "127.0.0.1:" + strconv.Itoa(port); got[0].Target != want {
		t.Errorf("direct probe target = %q want %q", got[0].Target, want)
	}
}

// 守护进程把 bind 写成具体网卡地址（而不是 0.0.0.0）时，只探 127.0.0.1
// 会误报成「连接被拒绝」。直连探测必须把本机每个地址都试一遍。
func TestProbeEntryDirectFindsBoundAddr(t *testing.T) {
	var bound string
	for _, host := range localProbeAddrs() {
		if host == "127.0.0.1" {
			continue
		}
		l, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
		if err != nil {
			continue
		}
		bound = l.Addr().String()
		defer l.Close()
		break
	}
	if bound == "" {
		t.Skip("no non-loopback IPv4 address to bind")
	}
	_, portText, _ := net.SplitHostPort(bound)
	port, _ := strconv.Atoi(portText)

	got := ProbeEntry(mustLookup(t, "sstp"), RelayService{
		Protocol: "sstp",
		Mode:     ModeDirect,
		Ports:    []RelayPort{{Proto: "tcp", Port: port}},
	})
	if len(got) != 1 || !got[0].OK {
		t.Fatalf("probe should find the daemon bound on %s: %+v", bound, got)
	}
}

// 用户把入口从 443 改成 1443、守护进程却还停在 443 时，必须报「端口对不上」，
// 而不是「守护进程没启动」——后者会把人引向完全错误的方向。
func TestProbeDirectDetectsPortMismatch(t *testing.T) {
	defaultPort := freePort(t, "tcp")
	l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(defaultPort))
	if err != nil {
		t.Fatalf("listen default port: %v", err)
	}
	defer l.Close()

	entryPort := freePort(t, "tcp")
	proto := Protocol{Name: "sstp", Ports: []Port{{Proto: "tcp", Port: defaultPort}}}
	got := ProbeEntry(proto, RelayService{
		Protocol: "sstp",
		Mode:     ModeDirect,
		Ports:    []RelayPort{{Proto: "tcp", Port: entryPort}},
	})
	if len(got) != 1 {
		t.Fatalf("want 1 probe, got %d", len(got))
	}
	if got[0].OK || got[0].Code != ProbePortMismatch {
		t.Fatalf("want portmismatch, got %+v", got[0])
	}
	if want := "127.0.0.1:" + strconv.Itoa(defaultPort); got[0].Target != want {
		t.Errorf("mismatch probe should point at the real port %q, got %q", want, got[0].Target)
	}
}

// 默认端口上听的可能是 nps 自己的域名代理（https_proxy_port=443）。
// 那不是守护进程，不能据此说「端口对不上」。
func TestProbeDirectIgnoresNpsOwnPort(t *testing.T) {
	ownPort := freePort(t, "tcp")
	l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(ownPort))
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer l.Close()

	old := beego.AppConfig.String("https_proxy_port")
	if err := beego.AppConfig.Set("https_proxy_port", strconv.Itoa(ownPort)); err != nil {
		t.Fatalf("set config: %v", err)
	}
	defer func() { _ = beego.AppConfig.Set("https_proxy_port", old) }()

	entryPort := freePort(t, "tcp")
	proto := Protocol{Name: "sstp", Ports: []Port{{Proto: "tcp", Port: ownPort}}}
	got := ProbeEntry(proto, RelayService{
		Protocol: "sstp",
		Mode:     ModeDirect,
		Ports:    []RelayPort{{Proto: "tcp", Port: entryPort}},
	})
	if len(got) != 1 || got[0].Code == ProbePortMismatch {
		t.Fatalf("nps's own port must not be reported as the daemon: %+v", got)
	}
}

// GRE / ESP 没有端口，中继不了但能直连；SOCKS5 两条路都不通
func TestCanDirectCoversGREProtocols(t *testing.T) {
	for _, name := range []string{"pptp", "l2tp", "ipsec", "ikev2", "sstp"} {
		p, ok := Lookup(name)
		if !ok {
			t.Fatalf("%s missing from protocol table", name)
		}
		if !CanDirect(p) {
			t.Errorf("%s should be able to run directly: %s", name, directBlockReason(p))
		}
	}
	if p, _ := Lookup("socks5"); CanDirect(p) {
		t.Error("socks5 has no server-side listener and must not be direct-capable")
	}
}

// 直连启用时 nps 一个端口都不能占：占了就和守护进程抢同一个号
func TestSaveDirectDoesNotListen(t *testing.T) {
	s := NewServiceStore(filepath.Join(t.TempDir(), servicesFileName))
	defer Relay().StopAll()

	port := freePort(t, "tcp")
	if err := s.Save("pptp", []RelayPort{{Proto: "tcp", Port: port, Target: "127.0.0.1:1"}}, true, ModeDirect); err != nil {
		t.Fatalf("save direct: %v", err)
	}
	if Relay().Enabled("pptp") {
		t.Fatal("direct mode must not make nps listen")
	}
	if c, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), 500*time.Millisecond); err == nil {
		_ = c.Close()
		t.Fatal("port must stay free for the daemon")
	}
	got, ok := s.Get("pptp")
	if !ok || !got.Enabled || NormalizeMode(got.Mode) != ModeDirect {
		t.Fatalf("saved entry = %+v ok=%v", got, ok)
	}
	// 直连没有转发这一步，target 落盘后必须被清掉，否则页面上会显示一个假的转发地址
	if got.Ports[0].Target != "" {
		t.Errorf("direct mode should drop target, got %q", got.Ports[0].Target)
	}
}

// 直连也躲不开「端口被 nps 自己占着」这个坑：那样守护进程根本绑不上
func TestSaveDirectRejectsOwnPort(t *testing.T) {
	s := NewServiceStore(filepath.Join(t.TempDir(), servicesFileName))
	old := beego.AppConfig.String("https_proxy_port")
	if err := beego.AppConfig.Set("https_proxy_port", "443"); err != nil {
		t.Fatalf("set config: %v", err)
	}
	defer func() { _ = beego.AppConfig.Set("https_proxy_port", old) }()

	err := s.Save("sstp", []RelayPort{{Proto: "tcp", Port: 443}}, true, ModeDirect)
	if err == nil {
		t.Fatal("443 collides with https_proxy_port and must be rejected in direct mode too")
	}
	if !strings.Contains(err.Error(), "https_proxy_port") {
		t.Errorf("error should name the config key: %v", err)
	}
}

// 重启后直连入口不能被 Restore 改成「已停用」，也不能去监听端口
func TestRestoreKeepsDirectWithoutListening(t *testing.T) {
	path := filepath.Join(t.TempDir(), servicesFileName)
	port := freePort(t, "tcp")
	body := `[{"protocol":"sstp","enabled":true,"mode":"direct","ports":[{"proto":"tcp","port":` +
		strconv.Itoa(port) + `}],"updated_at":1}]`
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatalf("write: %v", err)
	}
	s := NewServiceStore(path)
	s.Restore()
	defer Relay().StopAll()

	if Relay().Enabled("sstp") {
		t.Fatal("restore must not start a relay for a direct entry")
	}
	got, ok := s.Get("sstp")
	if !ok || !got.Enabled {
		t.Fatalf("direct entry should stay enabled: %+v ok=%v", got, ok)
	}
}

// 直连的计划里不该出现隧道：建了只会和守护进程抢端口
func TestBuildPlanDirectHasNoTunnels(t *testing.T) {
	plan, err := BuildPlan(Request{
		Protocol:   "sstp",
		Mode:       ModeDirect,
		PublicHost: "156.238.229.201",
		Users:      []User{{Name: "alice", Password: "secret123"}},
	})
	if err != nil {
		t.Fatalf("build plan: %v", err)
	}
	if len(plan.Tunnels) != 0 {
		t.Fatalf("direct plan must not contain tunnels: %+v", plan.Tunnels)
	}
	if plan.Mode != ModeDirect || plan.Transport == TransportTunnel {
		t.Errorf("direct plan should not claim tunnel transport: mode=%s transport=%s", plan.Mode, plan.Transport)
	}
	for _, step := range plan.Steps {
		if strings.Contains(step, "在 nps 上建") {
			t.Errorf("direct plan should not tell the user to create a tunnel: %q", step)
		}
	}
	// 直连时 accel-pppd 自己听 443，不能又被写成中继的 10443
	if len(plan.Files) == 0 || strings.Contains(plan.Files[0].Content, "10443") {
		t.Errorf("direct accel config must not bind the relay port:\n%s", plan.Files[0].Content)
	}
}

// 中继的计划保持原样：隧道清单 + bind 到中继目标
func TestBuildPlanRelayKeepsTunnel(t *testing.T) {
	plan, err := BuildPlan(Request{
		Protocol:   "sstp",
		Mode:       ModeRelay,
		PublicHost: "vpn.example.com",
		Target:     "127.0.0.1:10443",
		Users:      []User{{Name: "alice", Password: "secret123"}},
	})
	if err != nil {
		t.Fatalf("build plan: %v", err)
	}
	if len(plan.Tunnels) != 1 || plan.Tunnels[0].Port != 443 {
		t.Fatalf("relay plan should contain the 443 tunnel: %+v", plan.Tunnels)
	}
	// bind 只认裸地址，端口必须单独给：写成 bind=host:port 会被 accel-pppd
	// 静默忽略并退回默认端口（SSTP 就是 443），与 nps 的域名代理撞车
	if !strings.Contains(plan.Files[0].Content, "bind=127.0.0.1\n") ||
		!strings.Contains(plan.Files[0].Content, "port=10443\n") {
		t.Errorf("relay plan should split bind and port:\n%s", plan.Files[0].Content)
	}
}
