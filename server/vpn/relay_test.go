package vpn

// 服务端直通的回归用例：nps 自己在服务端监听，把字节流转给本机守护进程。
// 这里用真实 socket 跑一遍，不 mock——转发层的问题（半关、回包地址、会话泄漏）
// 只有真连一次才看得见。

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/astaxie/beego"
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
	_, rx, tx := m.Totals("sstp")
	if rx == 0 || tx == 0 {
		t.Errorf("traffic should be counted, rx=%d tx=%d", rx, tx)
	}
	// 关闭是两段式的（先传播半关，再等另一个方向收尾），所以要等计数回落
	for i := 0; i < 60; i++ {
		if conns, _, _ := m.Totals("sstp"); conns == 0 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	conns, _, _ := m.Totals("sstp")
	t.Errorf("conns should drop back to 0, got %d", conns)
}

// PPP 断开时客户端先半关写方向，守护进程还有最后一段回包在路上。
// 只要一个方向结束就把两侧都关掉，客户端会看到连接被掐断、回包丢掉。
func TestRelayTCPHalfCloseDrain(t *testing.T) {
	backend, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("backend listen: %v", err)
	}
	defer backend.Close()
	go func() {
		c, err := backend.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		// 读满到 EOF（客户端半关）再回一段，模拟服务端在关闭握手里回包
		_, _ = io.Copy(io.Discard, c)
		_, _ = c.Write([]byte("bye"))
	}()

	port := freePort(t, "tcp")
	m := &relayManager{listeners: map[string][]*relayListener{}, stats: map[string]*relayStats{}}
	if err := m.Start("sstp", []RelayPort{{Proto: "tcp", Port: port, Target: backend.Addr().String()}}); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer m.StopAll()

	c, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), 2*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c.Close()
	if _, err := c.Write([]byte("bye-request")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := c.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatalf("close write: %v", err)
	}
	buf := make([]byte, 3)
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.ReadFull(c, buf); err != nil {
		t.Fatalf("half-close drain lost the reply: %v", err)
	}
	if string(buf) != "bye" {
		t.Fatalf("got %q", string(buf))
	}
}

// 反代端口挂在公网上，被扫是常态：超过上限的连接要直接放掉，
// 不能每条都开一对 goroutine，也不能把监听拖下水。
func TestRelayTCPConnectionLimit(t *testing.T) {
	backend, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("backend listen: %v", err)
	}
	defer backend.Close()
	hold := make(chan struct{})
	defer close(hold)
	go func() {
		for {
			c, err := backend.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}(c)
		}
	}()

	old := relayMaxTCPConns
	relayMaxTCPConns = 1
	defer func() { relayMaxTCPConns = old }()

	port := freePort(t, "tcp")
	m := &relayManager{listeners: map[string][]*relayListener{}, stats: map[string]*relayStats{}}
	if err := m.Start("sstp", []RelayPort{{Proto: "tcp", Port: port, Target: backend.Addr().String()}}); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer m.StopAll()

	first, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), 2*time.Second)
	if err != nil {
		t.Fatalf("dial first: %v", err)
	}
	defer first.Close()
	select {
	case <-hold:
	case <-time.After(300 * time.Millisecond):
		// 给第一条留出被 accept 并占住名额的时间
	}

	second, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), 2*time.Second)
	if err != nil {
		t.Fatalf("dial second: %v", err)
	}
	defer second.Close()
	_, _ = second.Write([]byte("x"))
	_ = second.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 4)
	if n, err := second.Read(buf); err == nil {
		t.Fatalf("second connection should be dropped, got %q", string(buf[:n]))
	}

	// 名额放开后监听仍然可用
	_ = first.Close()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		third, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), time.Second)
		if err != nil {
			time.Sleep(50 * time.Millisecond)
			continue
		}
		defer third.Close()
		if _, err := third.Write([]byte("ok")); err != nil {
			time.Sleep(50 * time.Millisecond)
			continue
		}
		_ = third.SetReadDeadline(time.Now().Add(2 * time.Second))
		if n, err := third.Read(buf); err == nil && n == 2 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("listener should recover after the slot is released")
}

// SSTP 就是 TLS 上的 PPP：nps 不能自己终结 TLS，握手必须原样透传给守护进程。
// 这里用真实 TLS 跑一遍，客户端拿到的证书要来自后端，空闲后连接还得活着。
func TestRelayTLSPassthrough(t *testing.T) {
	cert := selfSignedCert(t, "sstp.test")
	pemCert := cert.Certificate[0]
	pool := x509.NewCertPool()
	parsed, err := x509.ParseCertificate(pemCert)
	if err != nil {
		t.Fatalf("parse cert: %v", err)
	}
	pool.AddCert(parsed)

	backend, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}})
	if err != nil {
		t.Fatalf("backend tls listen: %v", err)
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
				_, _ = io.Copy(c, c)
			}(c)
		}
	}()

	port := freePort(t, "tcp")
	m := &relayManager{listeners: map[string][]*relayListener{}, stats: map[string]*relayStats{}}
	if err := m.Start("sstp", []RelayPort{{Proto: "tcp", Port: port, Target: backend.Addr().String()}}); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer m.StopAll()

	dial := func() *tls.Conn {
		c, err := tls.DialWithDialer(&net.Dialer{Timeout: 3 * time.Second}, "tcp", "127.0.0.1:"+strconv.Itoa(port),
			&tls.Config{ServerName: "sstp.test", RootCAs: pool})
		if err != nil {
			t.Fatalf("tls dial through relay: %v", err)
		}
		return c
	}

	c := dial()
	defer c.Close()
	state := c.ConnectionState()
	if len(state.PeerCertificates) == 0 || state.PeerCertificates[0].Subject.CommonName != "sstp.test" {
		t.Fatalf("certificate did not come from the backend: %+v", state.PeerCertificates)
	}

	// 长连接：安静 6 秒后还要能用（旧的中转层会在 5 秒空闲后把连接掐掉）
	time.Sleep(6 * time.Second)
	if _, err := c.Write([]byte("after-idle")); err != nil {
		t.Fatalf("write after idle: %v", err)
	}
	buf := make([]byte, 10)
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadFull(c, buf); err != nil {
		t.Fatalf("read after idle: %v", err)
	}
	if string(buf) != "after-idle" {
		t.Fatalf("got %q", string(buf))
	}

	// 并发会话互不串流
	var wg sync.WaitGroup
	errs := make(chan error, 10)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 3 * time.Second}, "tcp", "127.0.0.1:"+strconv.Itoa(port),
				&tls.Config{ServerName: "sstp.test", RootCAs: pool})
			if err != nil {
				errs <- err
				return
			}
			defer conn.Close()
			msg := "session-" + strconv.Itoa(i)
			if _, err := conn.Write([]byte(msg)); err != nil {
				errs <- err
				return
			}
			got := make([]byte, len(msg))
			_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			if _, err := io.ReadFull(conn, got); err != nil {
				errs <- err
				return
			}
			if string(got) != msg {
				errs <- fmt.Errorf("session %d got %q", i, string(got))
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("concurrent session: %v", err)
	}
}

// selfSignedCert 生成一张自签证书，模拟 accel-pppd / strongSwan 挂在入口上的证书
func selfSignedCert(t *testing.T, cn string) tls.Certificate {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("gen key: %v", err)
	}
	tpl := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: cn},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{cn},
	}
	der, err := x509.CreateCertificate(rand.Reader, &tpl, &tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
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

// 443 之类被 nps 自己的域名代理占着时，启用必须当场报错。
// 否则页面上显示「已启用」，流量却全被 https 代理接走（Windows 上两边都能 bind 成功）。
func TestServiceStoreRejectsOwnPort(t *testing.T) {
	s := NewServiceStore(filepath.Join(t.TempDir(), servicesFileName))
	old := beego.AppConfig.String("https_proxy_port")
	if err := beego.AppConfig.Set("https_proxy_port", "443"); err != nil {
		t.Fatalf("set config: %v", err)
	}
	defer func() { _ = beego.AppConfig.Set("https_proxy_port", old) }()

	err := s.Save("sstp", []RelayPort{{Proto: "tcp", Port: 443, Target: "127.0.0.1:10443"}}, true)
	if err == nil {
		Relay().StopAll()
		t.Fatal("port 443 collides with https_proxy_port and must be rejected")
	}
	// 提示必须给出能直接照做的两条路：换个端口（并说明换哪个），或把占用它的配置留空
	for _, want := range []string{"443", "https_proxy_port", "1443", "留空"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error should mention %q: %v", want, err)
		}
	}
	if _, ok := s.Get("sstp"); ok {
		t.Fatal("rejected service must not be saved")
	}
	// 换成没人用的端口要能正常启用
	if err := s.Save("sstp", []RelayPort{{Proto: "tcp", Port: freePort(t, "tcp"), Target: "127.0.0.1:10443"}}, true); err != nil {
		t.Fatalf("free port should work: %v", err)
	}
	Relay().StopAll()
}

// 记事本保存的 JSON 带 UTF-8 BOM，不能因此把整张表丢掉
func TestServiceStoreReadsBOM(t *testing.T) {
	path := filepath.Join(t.TempDir(), servicesFileName)
	body := `[{"protocol":"ikev2","enabled":false,"ports":[{"proto":"udp","port":500,"target":"127.0.0.1:10500"}],"updated_at":1}]`
	if err := os.WriteFile(path, append([]byte{0xEF, 0xBB, 0xBF}, body...), 0600); err != nil {
		t.Fatalf("write: %v", err)
	}
	got, ok := NewServiceStore(path).Get("ikev2")
	if !ok || len(got.Ports) != 1 || got.Ports[0].Port != 500 {
		t.Fatalf("BOM-prefixed file should still load: %+v ok=%v", got, ok)
	}
}
