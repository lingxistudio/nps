package vpn

// 服务端直通：VPN 由 nps 自己在服务端提供，不需要 npc、也不需要建隧道。
//
// 之前的做法是把公网端口映射到内网 VPN 服务端，这要求用户先去「新建隧道」页
// 一条条填端口和目标——但 VPN 本来就是服务端该给的能力，让管理员手工搬端口
// 是把实现细节推给了用户。这里改成 nps 进程内直接监听公网端口，把字节流转给
// 本机（或指定地址）上的 accel-pppd / strongSwan。
//
// 只转发 TCP/UDP。PPTP 的 GRE（IP 协议 47）与原生 ESP（IP 协议 50）没有端口，
// 用户态无法凭 net.Listen 收到，这两者必须让守护进程自己绑在公网地址上。

import (
	"errors"
	"fmt"
	"io"
	"net"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/astaxie/beego/logs"
)

const (
	// relayIdleTimeout 是 UDP 会话的静默回收时间。VPN 协商期间会有几秒空档，
	// 定太短会把正在协商的会话当成失效，太长则会话表只增不减。
	relayIdleTimeout = 120 * time.Second
	// relayBackendOffset 是目标端口的默认偏移：nps 占公网 443，accel-pppd 就别再抢 443。
	relayBackendOffset = 10000
)

// relayMaxTCPConns 是同时在转的 TCP 连接上限（所有入口合计）。公网端口被扫是常态，
// 没有上限时每条连接都会开一对 goroutine + 两块 32KB 缓冲。变量而非常量，
// 用例里要调小才能验证。
var relayMaxTCPConns int64 = 2048

// relayDrainTimeout 是一个方向结束后，等另一个方向收尾的上限。
// 客户端半关到守护进程回完最后一段通常只要几十毫秒，留宽一点给慢链路。
const relayDrainTimeout = 30 * time.Second

// DefaultTarget 给出某个公网端口的默认转发目标。
// 让守护进程用 10500/11701 这类端口，nps 才能占住公网的标准端口。
func DefaultTarget(port int) string {
	return "127.0.0.1:" + strconv.Itoa(port+relayBackendOffset)
}

// RelayPort 是一条监听规则。Target 为空时用 DefaultTarget(Port)。
type RelayPort struct {
	Proto  string `json:"proto"`
	Port   int    `json:"port"`
	Target string `json:"target"`
}

// 服务端 VPN 的两种拓扑。这个区分是必须的，因为它们的失效原因完全不同：
//   - 中继：nps 占公网端口，转给另一台机器上的守护进程。好处是守护进程可以藏在
//     NAT 后面；代价是守护进程看到的对端一律是 127.0.0.1，而且 GRE / ESP 转不了。
//   - 直连：守护进程与 nps 在同一台有公网 IP 的服务器上，自己绑公网端口。没有中间层，
//     客户端 IP 保留，六个协议全都能跑。这是单机部署该用的方式。
const (
	// ModeRelay 由 nps 转发到守护进程
	ModeRelay = "relay"
	// ModeDirect 守护进程自己占用公网端口，nps 不参与数据面
	ModeDirect = "direct"
)

// NormalizeMode 把空值和老配置当成中继，其余非法值也回落到中继
func NormalizeMode(mode string) string {
	if strings.ToLower(strings.TrimSpace(mode)) == ModeDirect {
		return ModeDirect
	}
	return ModeRelay
}

// RelayService 是一套已启用的服务端 VPN 入口，落盘到 conf/vpn_services.json
type RelayService struct {
	Protocol string      `json:"protocol"`
	Enabled  bool        `json:"enabled"`
	Mode     string      `json:"mode,omitempty"`
	Ports    []RelayPort `json:"ports"`
	// UpdatedAt 供页面显示「上次修改」，也用来判断配置是否被手工改过
	UpdatedAt int64 `json:"updated_at"`
}

// relayStats 是运行时计数，不落盘
type relayStats struct {
	conns   int64
	rxBytes int64
	txBytes int64
}

// relayListener 是一个正在监听的入口
type relayListener struct {
	proto  string
	port   int
	target string
	tcp    net.Listener
	udp    *net.UDPConn
	// 关掉时用 done 让 accept 循环与 UDP 会话一起退出
	done chan struct{}
	once sync.Once
}

func (l *relayListener) close() {
	l.once.Do(func() {
		close(l.done)
		if l.tcp != nil {
			_ = l.tcp.Close()
		}
		if l.udp != nil {
			_ = l.udp.Close()
		}
	})
}

// relayManager 管所有监听器。web 的开关最终都落到这里。
type relayManager struct {
	mu        sync.RWMutex
	listeners map[string][]*relayListener // key 是协议名
	stats     map[string]*relayStats
	// tcpConns 是当前正在转的 TCP 连接数，dropped 是被上限放掉的累计数
	tcpConns int64
	dropped  int64
}

var relays = &relayManager{
	listeners: make(map[string][]*relayListener),
	stats:     make(map[string]*relayStats),
}

// Relay 返回全局管理器
func Relay() *relayManager { return relays }

func (m *relayManager) statFor(protocol string) *relayStats {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.stats[protocol]
	if !ok {
		s = &relayStats{}
		m.stats[protocol] = s
	}
	return s
}

// Enabled 返回某协议当前是否在监听
func (m *relayManager) Enabled(protocol string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.listeners[protocol]) > 0
}

// Running 返回当前在监听的协议名，给页面做状态标记
func (m *relayManager) Running() map[string]bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[string]bool, len(m.listeners))
	for name, ls := range m.listeners {
		out[name] = len(ls) > 0
	}
	return out
}

// Totals 返回某协议的连接数与累计流量
func (m *relayManager) Totals(protocol string) (conns, rx, tx int64) {
	s := m.statFor(protocol)
	return atomic.LoadInt64(&s.conns), atomic.LoadInt64(&s.rxBytes), atomic.LoadInt64(&s.txBytes)
}

// Start 按给定端口启动监听。任何一条失败都回滚，避免留下半个服务。
func (m *relayManager) Start(protocol string, ports []RelayPort) error {
	protocol = strings.ToLower(strings.TrimSpace(protocol))
	if protocol == "" {
		return errors.New("protocol is required")
	}
	if len(ports) == 0 {
		return errors.New("no port to listen on")
	}
	m.Stop(protocol)

	started := make([]*relayListener, 0, len(ports))
	for _, p := range ports {
		proto := strings.ToLower(strings.TrimSpace(p.Proto))
		if p.Port <= 0 || p.Port > 65535 {
			m.closeAll(started)
			return fmt.Errorf("invalid port %d", p.Port)
		}
		target := strings.TrimSpace(p.Target)
		if target == "" {
			target = DefaultTarget(p.Port)
		}
		if _, _, err := net.SplitHostPort(target); err != nil {
			m.closeAll(started)
			return fmt.Errorf("invalid target %q: %v", target, err)
		}
		l := &relayListener{proto: proto, port: p.Port, target: target, done: make(chan struct{})}
		var err error
		switch proto {
		case "tcp":
			l.tcp, err = net.Listen("tcp", ":"+strconv.Itoa(p.Port))
			if err != nil {
				m.closeAll(started)
				return listenFailHint(protocol, proto, p.Port, err)
			}
			go m.serveTCP(protocol, l)
		case "udp":
			l.udp, err = net.ListenUDP("udp", &net.UDPAddr{Port: p.Port})
			if err != nil {
				m.closeAll(started)
				return listenFailHint(protocol, proto, p.Port, err)
			}
			go m.serveUDP(protocol, l)
		default:
			m.closeAll(started)
			return fmt.Errorf("protocol %q cannot be relayed: only tcp and udp can", p.Proto)
		}
		started = append(started, l)
	}

	m.mu.Lock()
	m.listeners[protocol] = started
	m.mu.Unlock()
	logs.Info("vpn service %s listening, %d port(s)", protocol, len(started))
	return nil
}

// Stop 停掉某协议的全部监听
func (m *relayManager) Stop(protocol string) {
	m.mu.Lock()
	ls := m.listeners[protocol]
	delete(m.listeners, protocol)
	m.mu.Unlock()
	m.closeAll(ls)
	if len(ls) > 0 {
		logs.Info("vpn service %s stopped", protocol)
	}
}

// StopAll 在进程退出或测试收尾时用
func (m *relayManager) StopAll() {
	m.mu.Lock()
	all := make([]*relayListener, 0, len(m.listeners))
	for name := range m.listeners {
		all = append(all, m.listeners[name]...)
		delete(m.listeners, name)
	}
	m.mu.Unlock()
	m.closeAll(all)
}

func (m *relayManager) closeAll(ls []*relayListener) {
	for _, l := range ls {
		l.close()
	}
}

// listenFailHint 把「端口绑不上」翻译成能照做的一句话。
//
// 500/4500（IKE）与 1723（PPTP 控制连接）是协议写死的端口，客户端只会连这几个号，
// 说「改成别的端口再试」会把人带偏：改了之后客户端根本连不到。这类端口撞车的真实
// 原因通常是本机已经有 IKE 服务在跑（Linux 的 strongSwan charon、Windows 的 IKEEXT），
// 而正确做法是让守护进程自己绑这些端口，nps 不要再抢。
func listenFailHint(protocol, proto string, port int, err error) error {
	fixed := ""
	switch {
	case proto == "udp" && (port == 500 || port == 4500):
		fixed = "500/4500 是 IKE 的固定端口，客户端只连这两个号，改成别的端口没有用。" +
			"本机多半已经在跑 IKE 服务（Linux 的 strongSwan charon、Windows 自带的 IKEEXT），" +
			"正确做法是让 strongSwan 自己绑 500/4500，nps 只负责放行这两个端口，不要开这个入口"
	case proto == "tcp" && port == 1723:
		fixed = "1723 是 PPTP 的控制端口，客户端只认它，改成别的端口没有用。" +
			"请让 accel-pppd 自己监听公网 1723，nps 不要开这个入口"
	}
	if fixed != "" {
		return fmt.Errorf("%s 的 %s/%d 监听失败（%v）。%s。查占用：%s",
			protocol, proto, port, err, fixed, portCheckHint(proto, port))
	}
	return fmt.Errorf("%s 的 %s/%d 监听失败（%v）：这个端口可能已被其它程序占用，改成别的端口再试。查占用：%s",
		protocol, proto, port, err, portCheckHint(proto, port))
}

// portCheckHint 给出当前系统上查「谁占着这个端口」的命令
func portCheckHint(proto string, port int) string {
	if runtime.GOOS == "windows" {
		return fmt.Sprintf("netstat -ano -p %s | findstr :%d，再按 PID 查是哪个进程", proto, port)
	}
	flag := "lnt"
	if proto == "udp" {
		flag = "lnu"
	}
	return fmt.Sprintf("ss -%sp | grep :%d", flag, port)
}

func (m *relayManager) serveTCP(protocol string, l *relayListener) {
	stat := m.statFor(protocol)
	for {
		c, err := l.tcp.Accept()
		if err != nil {
			select {
			case <-l.done:
			default:
				// 端口被关掉之外的错误：记一行继续，不能让一条坏连接拖垮整个监听
				logs.Warn("vpn service %s accept on tcp/%d: %v", protocol, l.port, err)
			}
			if l.isClosed() {
				return
			}
			continue
		}
		go m.pipeTCP(stat, l, c)
	}
}

func (l *relayListener) isClosed() bool {
	select {
	case <-l.done:
		return true
	default:
		return false
	}
}

// acquireTCP 占一个转发的名额。超限时按 RST 放掉，客户端能立刻看出是被限流，
// 而不是「拨号成功、一条数据都不回」这种最难查的状态。
func (m *relayManager) acquireTCP() bool {
	cur := atomic.AddInt64(&m.tcpConns, 1)
	if cur > atomic.LoadInt64(&relayMaxTCPConns) {
		atomic.AddInt64(&m.tcpConns, -1)
		// 被扫时每秒可能上千条，只在每 100 条时记一行，别把日志刷满
		if dropped := atomic.AddInt64(&m.dropped, 1); dropped%100 == 1 {
			logs.Warn("vpn relay: tcp conns reached the limit %d, %d conn(s) dropped so far", relayMaxTCPConns, dropped)
		}
		return false
	}
	return true
}

// pipeTCP 把一条 TCP 连接接到 target 上。SSTP 是长连接（TLS 隧道一直挂着），
// 所以不能用空闲超时收尾，只能等方向真的结束。
func (m *relayManager) pipeTCP(stat *relayStats, l *relayListener, c net.Conn) {
	if !m.acquireTCP() {
		if tc, ok := c.(*net.TCPConn); ok {
			_ = tc.SetLinger(0)
		}
		_ = c.Close()
		return
	}
	defer func() { atomic.AddInt64(&m.tcpConns, -1) }()
	defer c.Close()

	// KeepAlive 是长连接的命门：SSTP 建成后可以长时间没有数据，
	// 没有探测就发现不了对端已经掉电或 NAT 映射早就超时。
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	up, err := dialer.Dial("tcp", l.target)
	if err != nil {
		logs.Warn("vpn service: cannot reach %s (%v); is accel-pppd / strongSwan listening on that port?", l.target, err)
		return
	}
	defer up.Close()
	atomic.AddInt64(&stat.conns, 1)
	defer atomic.AddInt64(&stat.conns, -1)

	done := make(chan struct{}, 2)
	go func() {
		n, _ := io.Copy(up, c)
		atomic.AddInt64(&stat.txBytes, n)
		closeWrite(up)
		done <- struct{}{}
	}()
	go func() {
		n, _ := io.Copy(c, up)
		atomic.AddInt64(&stat.rxBytes, n)
		closeWrite(c)
		done <- struct{}{}
	}()

	select {
	case <-done:
	case <-l.done:
		return
	}
	// 一个方向结束不等于两端都没话说：客户端半关之后，守护进程往往还要在
	// 关闭握手里回最后一段。这里立刻返回会把那段回包截掉（0.36.1 之前就是这样）。
	select {
	case <-done:
	case <-l.done:
	case <-time.After(relayDrainTimeout):
	}
}

// closeWrite 只关写方向，读方向留给对端收尾；非 TCP 连接（测试里的 pipe）直接跳过
func closeWrite(c net.Conn) {
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.CloseWrite()
	}
}

// udpSession 是「一个客户端地址 → 一条到 target 的连接」的映射。
// 不按客户端建 socket 就没法把回包还给正确的人。
type udpSession struct {
	conn     *net.UDPConn
	lastSeen int64 // unix nano，供 sweeper 回收
}

func (m *relayManager) serveUDP(protocol string, l *relayListener) {
	stat := m.statFor(protocol)
	raddr, err := net.ResolveUDPAddr("udp", l.target)
	if err != nil {
		logs.Error("vpn service %s: bad target %s: %v", protocol, l.target, err)
		return
	}
	var (
		sessMu   sync.Mutex
		sessions = make(map[string]*udpSession)
	)

	// sweeper：静默超时的会话连 socket 一起回收，否则会话表只增不减
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-l.done:
				return
			case <-ticker.C:
				cut := time.Now().Add(-relayIdleTimeout).UnixNano()
				sessMu.Lock()
				for k, s := range sessions {
					if atomic.LoadInt64(&s.lastSeen) < cut {
						_ = s.conn.Close()
						delete(sessions, k)
					}
				}
				sessMu.Unlock()
			}
		}
	}()

	buf := make([]byte, 64*1024)
	for {
		n, from, err := l.udp.ReadFromUDP(buf)
		if err != nil {
			if l.isClosed() {
				break
			}
			logs.Warn("vpn service %s read udp/%d: %v", protocol, l.port, err)
			continue
		}
		key := from.String()
		sessMu.Lock()
		s, ok := sessions[key]
		if !ok {
			up, derr := net.DialUDP("udp", nil, raddr)
			if derr != nil {
				sessMu.Unlock()
				logs.Warn("vpn service dial %s: %v", l.target, derr)
				continue
			}
			s = &udpSession{conn: up}
			sessions[key] = s
			atomic.AddInt64(&stat.conns, 1)
			// 每个会话一条回程 goroutine，直到 socket 被关掉
			go func(sess *udpSession, client *net.UDPAddr) {
				rbuf := make([]byte, 64*1024)
				for {
					rn, rerr := sess.conn.Read(rbuf)
					if rerr != nil {
						atomic.AddInt64(&stat.conns, -1)
						return
					}
					atomic.AddInt64(&stat.rxBytes, int64(rn))
					if _, werr := l.udp.WriteToUDP(rbuf[:rn], client); werr != nil {
						atomic.AddInt64(&stat.conns, -1)
						return
					}
				}
			}(s, from)
		}
		atomic.StoreInt64(&s.lastSeen, time.Now().UnixNano())
		sessMu.Unlock()

		if _, werr := s.conn.Write(buf[:n]); werr != nil {
			logs.Warn("vpn service write to %s: %v", l.target, werr)
			continue
		}
		atomic.AddInt64(&stat.txBytes, int64(n))
	}

	// 监听关了：把所有会话一起收掉，不然回程 goroutine 会一直挂着
	sessMu.Lock()
	for k, s := range sessions {
		_ = s.conn.Close()
		delete(sessions, k)
	}
	sessMu.Unlock()
}

// RelayPorts 把协议表里的端口转成监听规则，供页面与「启用」按钮复用
func RelayPorts(p Protocol) []RelayPort {
	out := make([]RelayPort, 0, len(p.Ports))
	for _, port := range p.Ports {
		if port.Port == 0 {
			// GRE / ESP 没有端口，用户态转不了，直接不生成规则
			continue
		}
		out = append(out, RelayPort{
			Proto:  port.Proto,
			Port:   port.Port,
			Target: DefaultTarget(port.Port),
		})
	}
	return out
}

// DirectPorts 是直连模式下要记录的端口：只有端口号，不带转发目标。
// 页面上要靠它显示「守护进程该占哪几个端口」，也靠它做端口冲突检查。
func DirectPorts(p Protocol) []RelayPort {
	out := make([]RelayPort, 0, len(p.Ports))
	for _, port := range p.Ports {
		if port.Port == 0 {
			// GRE / ESP 没有端口，但它们照样要在防火墙里放行，另行在提示里说明
			continue
		}
		out = append(out, RelayPort{Proto: port.Proto, Port: port.Port})
	}
	return out
}

// CanRelay 判断某协议能否由 nps 在服务端中继。能中继的条件很窄：
// 数据面必须是单一 TCP/UDP 流，且守护进程能听在任意端口上。
//
// 逐条排掉的原因（写在这里，免得以后又被“加个开关”骗一次）：
//   - PPTP：数据面是 GRE（IP 协议 47），net.Listen 收不到；
//   - IPsec / IKEv2 / L2TP：客户端固定连 UDP 500/4500，中继会把源地址改成 127.0.0.1，
//     而且 500 与 4500 各自是一条独立的中继 socket，charon 看到的是两个不同对端，
//     表现成「协商进行到一半就断」，客户端只说“VPN 隧道失败”；
//   - SOCKS5：那是 npc 侧提供的隧道 mode，服务端没有对应监听。
//
// 剩下的 SSTP 是单个 TCP 流，TLS 在守护进程上终结，端口对客户端可见、可改，才能中继。
func CanRelay(p Protocol) bool { return relayBlockReason(p) == "" }

// relayBlockReason 说明某协议为什么不能中继。页面上必须给出具体原因，
// 只说「不支持」的话，用户会以为是 bug，反复点启用。
func relayBlockReason(p Protocol) string {
	switch p.Name {
	case "sstp":
		return ""
	case "pptp":
		return p.Title + " 的数据面是 GRE（IP 协议 47，没有端口），nps 用 net.Listen 收不到这些报文。请让 accel-pppd 直接监听公网 1723 并放行协议 47"
	case "ipsec", "ikev2", "l2tp":
		return p.Title + " 的客户端固定连 UDP 500/4500。中继会把源地址改成本机，500 与 4500 还是两条独立的中继 socket，守护进程会当成两个不同对端，协商到一半就断。请让 strongSwan 直接监听公网 500/4500，不要开中继"
	case "socks5":
		return "SOCKS5 是隧道的 mode，出口由 npc 侧提供，服务端没有可中继的监听"
	}
	return p.Title + " 的数据面无法用 TCP/UDP 中继"
}

// CanDirect 判断某协议能否由守护进程自己占用公网端口。
//
// 这和 CanRelay 几乎互补：GRE / ESP 没有端口，只能直连；而 SOCKS5 根本没有
// 服务端监听，两条路都不通。直连不需要「边界机」——nps 和守护进程跑在同一台
// 有公网 IP 的服务器上时，这台机器自己就是边界机。
func CanDirect(p Protocol) bool { return directBlockReason(p) == "" }

func directBlockReason(p Protocol) string {
	if p.Name == "socks5" {
		return "SOCKS5 由 npc 侧提供出口，服务端没有可监听的端口。请在「新建隧道」里用 mode=socks5 建一条"
	}
	return ""
}
