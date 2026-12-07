package vpn

// 后端探测：VPN 入口和守护进程是两个独立的东西，入口起来了不等于守护进程在听。
// 客户端拨号失败时只会说「尝试的 VPN 隧道失败」，什么信息都没有，
// 所以后台必须自己回答一个问题：这个端口上到底有没有进程在应答。

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// probeTimeout 是探测单个后端的超时。被拒绝时是立刻返回的，
// 只有目标在另一台机器且中间丢包时才会等满这个时间。
const probeTimeout = 600 * time.Millisecond

// 探测结论的机器码。页面按它去 languages.xml 取词条，
// 服务端不在这里拼中文，否则英文界面上会冒出中文句子。
const (
	ProbeOK      = "ok"
	ProbeRefused = "refused"
	ProbeTimeout = "timeout"
	ProbeNoUDP   = "udp"
	ProbeBadAddr = "bad"
	ProbeError   = "error"
	// ProbePortMismatch：入口写的端口没人听，但协议的默认端口有人在听。
	// 这几乎总是「只改了 nps 这一侧的端口，守护进程还停在默认端口上」，
	// 与「压根没启动」的处置方式完全不同，必须分开告诉用户。
	ProbePortMismatch = "portmismatch"
	// UDP 的两个确定结论。UDP 没有握手，但「本机有没有进程绑这个端口」
	// 是可以查出来的：已绑定 / 没绑定。查不出来时才退回 ProbeNoUDP。
	ProbeUDPBound = "udpbound"
	ProbeUDPFree  = "udpfree"
)

// ProbeResult 是一次后端探测的结果
type ProbeResult struct {
	Proto  string `json:"proto"`
	Target string `json:"target"`
	OK     bool   `json:"ok"`
	Code   string `json:"code"`
	// Detail 是中文的诊断说明，给日志与 API 用；后台页面不渲染它，
	// 否则英文界面会冒出中文句子。
	Detail string `json:"detail"`
	// Cmd 是「谁占着这个端口」的查占用命令。它是命令行原文，
	// 中英文界面都照原样显示，所以可以直接渲染给用户复制执行——
	// 页面之前只渲染结论词条，这句话指向的命令从没上过页面。
	Cmd string `json:"cmd,omitempty"`
}

// ProbeBackend 检查 proto/target 上有没有进程在应答。
//
// TCP 有三次握手，对端拒绝就是确定没人听。UDP 没有握手，但「本机有没有进程
// 绑在这个端口上」仍然查得出来，分两种情况：
//   - 目标是本机且系统能枚举绑定（Linux 的 /proc/net/udp*）→ 直接给确定答案，
//     这正是 IKEv2 / L2TP 这类只有 UDP 端口的协议最需要的结论；
//   - 跨机器或平台查不了 → 发一个探测包，只有收到 ICMP 端口不可达才敢说没人听，
//     什么也没收到就只能说不确定，绝不编一个假结论。
func ProbeBackend(proto, target string) ProbeResult {
	proto = strings.ToLower(strings.TrimSpace(proto))
	target = strings.TrimSpace(target)
	out := ProbeResult{Proto: proto, Target: target}
	port, ok := splitPort(target)
	if ok == false {
		out.Code = ProbeBadAddr
		out.Detail = fmt.Sprintf("%q 不是 host:port 形式", target)
		return out
	}
	if proto == "udp" {
		return probeUDP(proto, target, port)
	}
	if proto != "tcp" {
		out.Code = ProbeNoUDP
		out.Detail = "无法判断 " + proto + " 端口上有没有进程绑定，执行查占用命令确认"
		out.Cmd = portCheckHint(proto, port)
		return out
	}
	c, err := net.DialTimeout("tcp", target, probeTimeout)
	if err != nil {
		out.Code, out.Detail = probeFailure(err)
		out.Cmd = portCheckHint(proto, port)
		return out
	}
	_ = c.Close()
	out.OK = true
	out.Code = ProbeOK
	out.Detail = "有进程在监听"
	return out
}

// probeUDP 判断 UDP 端口上有没有进程绑定。
func probeUDP(proto, target string, port int) ProbeResult {
	out := ProbeResult{Proto: proto, Target: target}
	host, _, err := net.SplitHostPort(target)
	if err == nil && isLocalHost(host) {
		if bound, known := udpBoundLocal(port); known {
			if bound {
				out.OK = true
				out.Code = ProbeUDPBound
				out.Detail = "本机有进程绑定了这个 UDP 端口（看不出是哪个进程）"
			} else {
				out.Code = ProbeUDPFree
				out.Detail = "本机没有任何进程绑定这个 UDP 端口，守护进程没启动，或绑在了别的端口"
				// 结论已经是确定的「没人绑」，下一步是把守护进程拉起来，
				// 所以不给查占用命令，页面改给守护进程提示。
			}
			return out
		}
	}
	if code, detail := probeUDPICMP(target); code != "" {
		out.Code, out.Detail = code, detail
		out.OK = code == ProbeUDPBound
		// ICMP 判定失败时唯一能自己确认的手段就是查绑定，命令照给
		if code != ProbeUDPBound {
			out.Cmd = portCheckHint("udp", port)
		}
		return out
	}
	out.Code = ProbeNoUDP
	out.Detail = "无法判断这个 UDP 端口上有没有进程绑定，执行查占用命令确认"
	out.Cmd = portCheckHint("udp", port)
	return out
}

// probeUDPICMP 发一个最小 UDP 包，靠 ICMP 端口不可达判断对端有没有监听。
//
// 只在前面的枚举手段不可用时才走到这里。包体是一个 0x00 字节，
// IKE / L2TP 这类服务会当作无效报文直接丢弃，不会影响已有会话。
// 拿不到 ICMP 时返回空码，由调用方如实回答「不确定」。
func probeUDPICMP(target string) (code, detail string) {
	c, err := net.DialTimeout("udp", target, probeTimeout)
	if err != nil {
		return "", ""
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(probeTimeout))
	if _, err := c.Write([]byte{0}); err != nil {
		return "", ""
	}
	buf := make([]byte, 64)
	n, err := c.Read(buf)
	if err == nil {
		// 对端真的回包了，说明有人在处理
		return ProbeUDPBound, fmt.Sprintf("对端回了 %d 字节，说明有进程在处理", n)
	}
	low := strings.ToLower(err.Error())
	if strings.Contains(low, "refused") || strings.Contains(low, "10054") || strings.Contains(low, "reset") {
		return ProbeUDPFree, "收到 ICMP 端口不可达：这个 UDP 端口上没有进程绑定"
	}
	return "", ""
}

// isLocalHost 判断地址是不是本机，只有本机才能用枚举绑定的办法给出确定结论
func isLocalHost(host string) bool {
	host = strings.TrimSpace(host)
	if host == "" || host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	if ip.IsLoopback() || ip.IsUnspecified() {
		return true
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, a := range addrs {
		if ipnet, ok := a.(*net.IPNet); ok && ipnet.IP.Equal(ip) {
			return true
		}
	}
	return false
}

// ProbeEntry 探测一个已保存的入口该看哪个地址。
// 中继模式转给后台守护进程（target）；直连模式 nps 不占端口、守护进程自己监听，
// 所以要逐个本机地址去试——accel-pppd 的 bind 常写成具体的公网 IP，
// 只探 127.0.0.1 会把「正在监听」误报成「连接被拒绝」。
func ProbeEntry(p Protocol, svc RelayService) []ProbeResult {
	out := make([]ProbeResult, 0, len(svc.Ports))
	direct := NormalizeMode(svc.Mode) == ModeDirect
	for _, rp := range svc.Ports {
		proto := strings.ToLower(strings.TrimSpace(rp.Proto))
		if direct {
			out = append(out, probeDirect(p, proto, rp.Port))
			continue
		}
		target := strings.TrimSpace(rp.Target)
		if target == "" {
			target = DefaultTarget(rp.Port)
		}
		out = append(out, ProbeBackend(proto, target))
	}
	return out
}

// probeDirect 判断直连模式下守护进程有没有在本机该端口上监听。
func probeDirect(p Protocol, proto string, port int) ProbeResult {
	hosts := localProbeAddrs()
	if proto != "tcp" {
		// UDP 查的是端口绑定，与绑在哪个网卡地址无关，探一次就够
		hosts = []string{"127.0.0.1"}
	}
	var first ProbeResult
	for _, host := range hosts {
		got := ProbeBackend(proto, net.JoinHostPort(host, strconv.Itoa(port)))
		if got.OK {
			return got
		}
		if first.Code == "" {
			first = got
		}
	}
	// 本机所有地址都不通时，再回答一个更有用的问题：是不是端口对不上。
	// 把入口从 443 改成 1443、从 500 改成 1500 时，守护进程往往还停在默认端口，
	// 这时说「守护进程没启动」会把人引向错误的方向。
	if hit, ok := probeOtherPorts(p, proto, port); ok {
		return hit
	}
	return first
}

// probeOtherPorts 看该协议的其它默认端口上有没有进程在听，用于识别「端口对不上」。
func probeOtherPorts(p Protocol, proto string, port int) (ProbeResult, bool) {
	own := npsOwnPorts()
	for _, dp := range p.Ports {
		if dp.Port == 0 || dp.Port == port || strings.ToLower(dp.Proto) != proto {
			continue
		}
		if _, mine := own[dp.Port]; mine {
			// 443 上可能是 nps 自己的域名代理，那不是守护进程，不能算命中
			continue
		}
		addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(dp.Port))
		if hit := ProbeBackend(proto, addr); hit.OK {
			return ProbeResult{Proto: proto, Target: addr, Code: ProbePortMismatch,
				Detail: fmt.Sprintf("%d 上有进程绑定该端口，但入口写的是 %d：确认守护进程实际监听的是哪个端口", dp.Port, port)}, true
		}
	}
	return ProbeResult{}, false
}

// localProbeAddrs 是探测时依次尝试的本机地址。
// 只取 IPv4 与最多几个网卡：VPN 入口不会绑在 IPv6 链路本地地址上，
// 而每多一个候选就多一次最长 probeTimeout 的等待。
func localProbeAddrs() []string {
	out := []string{"127.0.0.1"}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return out
	}
	for _, a := range addrs {
		ipnet, ok := a.(*net.IPNet)
		if !ok || ipnet.IP.To4() == nil || ipnet.IP.IsLoopback() || ipnet.IP.IsLinkLocalUnicast() {
			continue
		}
		out = append(out, ipnet.IP.String())
		if len(out) >= 4 {
			break
		}
	}
	return out
}

// probeFailure 把拨号错误翻成机器码 + 一句能照做的话。
// 用字符串匹配而不是 syscall 常量：Windows 与 Linux 的 errno 编号不同，
// 而这里是给人看的诊断，不值得为此引平台文件。
func probeFailure(err error) (code, detail string) {
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return ProbeTimeout, "连接超时：目标不可达，或被中间防火墙丢包"
	}
	low := strings.ToLower(err.Error())
	switch {
	case strings.Contains(low, "refused"), strings.Contains(low, "10061"):
		return ProbeRefused, "连接被拒绝：这个端口上没有进程在监听（守护进程没起来，或绑在了别的端口）"
	case strings.Contains(low, "timeout"), strings.Contains(low, "timed out"):
		return ProbeTimeout, "连接超时：目标不可达，或被中间防火墙丢包"
	}
	return ProbeError, err.Error()
}

// splitPort 从 host:port 里取端口号
func splitPort(addr string) (int, bool) {
	_, portText, err := net.SplitHostPort(addr)
	if err != nil || portText == "" {
		return 0, false
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port <= 0 || port > 65535 {
		return 0, false
	}
	return port, true
}

// udpBoundLocal 判断本机 UDP 端口有没有被进程绑定。
//
// 这个问题有确定答案，只是两条路都依赖系统：
//   - Linux 读 /proc/net/udp*，直接列着所有绑定；
//   - Windows 解析 netstat -ano -p udp（Go 标准库没有等价的枚举接口）。
//
// 拿到答案就返回 known=true，绝不会把「查不到」说成「没绑定」。
func udpBoundLocal(port int) (bound, known bool) {
	ports, known := localUDPPorts()
	if !known {
		return false, false
	}
	return ports[port], true
}

// localUDPPorts 列出本机所有已绑定的 UDP 端口
func localUDPPorts() (map[int]bool, bool) {
	if runtime.GOOS == "windows" {
		return windowsUDPPorts()
	}
	return procUDPPorts()
}

// procUDPPorts 从 /proc/net/udp* 读出已绑定的端口。
// 两个文件都读不到（非 Linux、或 /proc 被裁剪）时返回 known=false。
func procUDPPorts() (map[int]bool, bool) {
	ports := make(map[int]bool)
	readable := false
	for _, file := range []string{"/proc/net/udp", "/proc/net/udp6"} {
		data, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		readable = true
		for p := range procNetUDPPorts(string(data)) {
			ports[p] = true
		}
	}
	return ports, readable
}

// windowsUDPPorts 解析 netstat 的输出。整张表缓存几秒：
// 页面一次渲染要探好几个端口，没必要为每个端口起一个进程。
func windowsUDPPorts() (map[int]bool, bool) {
	udpTableMu.Lock()
	defer udpTableMu.Unlock()
	if udpTablePorts != nil && time.Since(udpTableAt) < udpTableTTL {
		return udpTablePorts, true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "netstat", "-ano", "-p", "udp").Output()
	if err != nil {
		udpTablePorts = nil
		return nil, false
	}
	udpTablePorts, udpTableAt = parseNetstatUDPPorts(string(out)), time.Now()
	return udpTablePorts, true
}

// parseNetstatUDPPorts 从 netstat 输出里取本地 UDP 端口。
// 数据行的协议名固定是 "UDP"，不随系统语言变化；地址在第 2 列，
// 形如 0.0.0.0:500 或 [::]:500，取最后一个冒号之后的部分。
func parseNetstatUDPPorts(out string) map[int]bool {
	ports := make(map[int]bool, 16)
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || !strings.EqualFold(fields[0], "UDP") {
			continue
		}
		idx := strings.LastIndex(fields[1], ":")
		if idx < 0 {
			continue
		}
		if p, err := strconv.Atoi(fields[1][idx+1:]); err == nil && p > 0 && p <= 65535 {
			ports[p] = true
		}
	}
	return ports
}

// procNetUDPPorts 在 /proc/net/udp 的内容里找出所有本地端口。
// 每行格式是 `sl local_address rem_address st ...`，
// local_address 写作「十六进制 IP:四位十六进制端口」，例如 00000000:01F4。
func procNetUDPPorts(data string) map[int]bool {
	ports := make(map[int]bool, 16)
	for _, line := range strings.Split(data, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		idx := strings.LastIndex(fields[1], ":")
		if idx < 0 {
			continue
		}
		if p, err := strconv.ParseInt(fields[1][idx+1:], 16, 32); err == nil && p > 0 && p <= 65535 {
			ports[int(p)] = true
		}
	}
	return ports
}

// procNetUDPHasPort 判断 /proc/net/udp 的内容里有没有某个端口
func procNetUDPHasPort(data string, port int) bool {
	return procNetUDPPorts(data)[port]
}

// UDP 绑定表缓存，只在 Windows 解析 netstat 时使用
var (
	udpTableMu    sync.Mutex
	udpTablePorts map[int]bool
	udpTableAt    time.Time
)

// udpTableTTL 是 netstat 结果的复用时间：点「启用」后立刻刷新页面也能看到新状态
const udpTableTTL = 2 * time.Second
