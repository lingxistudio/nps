package vpn

// 服务端直通的回归用例：nps 自己在服务端监听，把字节流转给本机守护进程。
// 这里用真实 socket 跑一遍，不 mock——转发层的问题（半关、回包地址、会话泄漏）
// 只有真连一次才看得见。

import (
	"io"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// freePort 取一个当前可用的高位端口。用完立即关掉，重启监听前不会撞端口。
func freePort(t *testing.T, network string) int {
	t.Helper()
	switch network {
	case "udp":
		c, err := net.ListenUDP("udp", &net.UDPAddr{Port: 0})
		if err != nil {
			t.Fatalf("listen udp: %v", err)
		}
		p := c.LocalAddr().(*net.UDPAddr).Port
		_ = c.Close()
		return p
	default:
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen tcp: %v", err)
		}
		p := l.Addr().(*net.TCPAddr).Port
		_ = l.Close()
		return p
	}
}

// 目标是本机同端口 +10000，否则守护进程要去抢公网端口
func TestDefaultTargetOffset(t *testing.T) {
	if got := DefaultTarget(443); got != "127.0.0.1:10443" {
		t.Fatalf("got %q", got)
	}
	if got := DefaultTarget(1701); got != "127.0.0.1:11701" {
		t.Fatalf("got %q", got)
	}
}

// GRE / ESP 没有端口，不能生成监听规则；SSTP 有，必须能
func TestCanRelay(t *testing.T) {
	cases := map[string]bool{"sstp": true, "ikev2": true, "l2tp": true, "pptp": false, "ipsec": false, "socks5": true}
	for name, want := range cases {
		p, ok := Lookup(name)
		if !ok {
			t.Fatalf("unknown protocol %s", name)
		}
		if got := CanRelay(p); got != want {
			t.Errorf("%s: CanRelay=%v want %v", name, got, want)
		}
	}
	if ports := RelayPorts(mustLookup(t, "pptp")); len(ports) != 1 || ports[0].Port != 1723 {
		// PPTP 的 GRE 被跳过，只剩控制连接的 1723
		t.Fatalf("pptp ports: %+v", ports)
	}
}

func mustLookup(t *testing.T, name string) Protocol {
	t.Helper()
	p, ok := Lookup(name)
	if !ok {
		t.Fatalf("unknown protocol %s", name)
	}
	return p
}

// TCP：一条连接建起来后两个方向都要通，断开后监听仍在（SSTP 是长连接，客户端重连很常见）
func TestRelayTCPForwards(t *testing.T) {
	backend, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("backend listen: %v", err)
	}
	defer backend.Close()
	go func() {
		for {
			c, err := backend.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, _ = io.Copy(c, c) // 回声
			}(c)
		}
	}()

	port := freePort(t, "tcp")
	m := &relayManager{listeners: map[string][]*relayListener{}, stats: map[string]*relayStats{}}
	if err := m.Start("sstp", []RelayPort{{Proto: "tcp", Port: port, Target: backend.Addr().String()}}); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer m.StopAll()

	for round := 1; round <= 2; round++ {
		c, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), 2*time.Second)
		if err != nil {
			t.Fatalf("round %d dial: %v", round, err)
		}
		msg := "sstp-hello-" + strconv.Itoa(round)
		if _, err := c.Write([]byte(msg)); err != nil {
			t.Fatalf("round %d write: %v", round, err)
		}
		buf := make([]byte, len(msg))
		_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
		if _, err := io.ReadFull(c, buf); err != nil {
			t.Fatalf("round %d read: %v", round, err)
		}
		if string(buf) != msg {
			t.Fatalf("round %d got %q", round, string(buf))
		}
		_ = c.Close()
	}
	conns, rx, tx := m.Totals("sstp")
	if conns != 0 {
		t.Errorf("conns should drop back to 0, got %d", conns)
	}
	if rx == 0 || tx == 0 {
		t.Errorf("traffic should be counted, rx=%d tx=%d", rx, tx)
	}
}

// UDP：同一个客户端地址复用同一条会话，回包要回到发起方
func TestRelayUDPSessions(t *testing.T) {
	backend, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("backend: %v", err)
	}
	defer backend.Close()
	go func() {
		buf := make([]byte, 2048)
		for {
			n, addr, err := backend.ReadFromUDP(buf)
			if err != nil {
				return
			}
			_, _ = backend.WriteToUDP(append([]byte("echo:"), buf[:n]...), addr)
		}
	}()

	port := freePort(t, "udp")
	m := &relayManager{listeners: map[string][]*relayListener{}, stats: map[string]*relayStats{}}
	if err := m.Start("ikev2", []RelayPort{{Proto: "udp", Port: port, Target: backend.LocalAddr().String()}}); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer m.StopAll()

	c, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c.Close()
	for round := 1; round <= 2; round++ {
		msg := "ike-" + strconv.Itoa(round)
		if _, err := c.Write([]byte(msg)); err != nil {
			t.Fatalf("round %d write: %v", round, err)
		}
		buf := make([]byte, 256)
		_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
		n, err := c.Read(buf)
		if err != nil {
			t.Fatalf("round %d read: %v", round, err)
		}
		if want := "echo:" + msg; string(buf[:n]) != want {
			t.Fatalf("round %d got %q want %q", round, string(buf[:n]), want)
		}
	}
	// 同一源端口只应建一条会话
	if conns, _, _ := m.Totals("ikev2"); conns != 1 {
		t.Errorf("want 1 session, got %d", conns)
	}
}

// 端口被别的程序占用时要报错，而不是静默让页面显示「已启用」。
// Windows 允许同端口重复 bind，所以这里用非法监听地址触发同一条错误分支。
func TestRelayStartFailsOnBadTarget(t *testing.T) {
	m := &relayManager{listeners: map[string][]*relayListener{}, stats: map[string]*relayStats{}}
	err := m.Start("sstp", []RelayPort{{Proto: "tcp", Port: freePort(t, "tcp"), Target: "127.0.0.1-not-a-port"}})
	if err == nil {
		m.StopAll()
		t.Fatal("expected error on bad target")
	}
	if !strings.Contains(err.Error(), "invalid target") {
		t.Fatalf("error should mention target: %v", err)
	}
}

// GRE 没有端口，Start 必须拒绝，否则会盯上一个不存在的协议名
func TestRelayRejectsNonTCPUDPSpec(t *testing.T) {
	m := &relayManager{listeners: map[string][]*relayListener{}, stats: map[string]*relayStats{}}
	if err := m.Start("pptp", []RelayPort{{Proto: "gre", Port: 0, Target: "127.0.0.1:9"}}); err == nil {
		m.StopAll()
		t.Fatal("expected error for gre")
	}
}

// 服务表：启用会真的监听，停用会真的关端口，配置能落盘重载
func TestServiceStoreToggleAndReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), servicesFileName)
	s := NewServiceStore(path)

	port := freePort(t, "tcp")
	ports := []RelayPort{{Proto: "tcp", Port: port, Target: "127.0.0.1:9"}}
	if err := s.Save("sstp", ports, true); err != nil {
		t.Fatalf("save enabled: %v", err)
	}
	// 端口确实在监听
	c, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), 2*time.Second)
	if err != nil {
		t.Fatalf("port should be listening: %v", err)
	}
	_ = c.Close()

	reloaded := NewServiceStore(path)
	got, ok := reloaded.Get("sstp")
	if !ok || !got.Enabled || len(got.Ports) != 1 || got.Ports[0].Port != port {
		t.Fatalf("reload got %+v ok=%v", got, ok)
	}

	if err := s.Save("sstp", ports, false); err != nil {
		t.Fatalf("save disabled: %v", err)
	}
	if _, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), 500*time.Millisecond); err == nil {
		t.Fatal("port should be closed after disable")
	}
	Relay().StopAll()
}

// PPTP / IPsec 不允许在服务端启用：没有端口可转发，硬开只会骗人
func TestServiceStoreRejectsEdgeOnly(t *testing.T) {
	s := NewServiceStore(filepath.Join(t.TempDir(), servicesFileName))
	for _, name := range []string{"pptp", "ipsec"} {
		if err := s.Save(name, nil, true); err == nil {
			t.Fatalf("%s should be rejected", name)
		}
	}
}
