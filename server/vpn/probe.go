package vpn

// 后端探测：VPN 入口和守护进程是两个独立的东西，入口起来了不等于守护进程在听。
// 客户端拨号失败时只会说「尝试的 VPN 隧道失败」，什么信息都没有，
// 所以后台必须自己回答一个问题：这个端口上到底有没有进程在应答。

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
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
)

// ProbeResult 是一次后端探测的结果
type ProbeResult struct {
	Proto  string `json:"proto"`
	Target string `json:"target"`
	OK     bool   `json:"ok"`
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

// ProbeBackend 检查 proto/target 上有没有进程在应答。
//
// 只有 TCP 能给出确定结论：TCP 有三次握手，对端拒绝就是没人听。
// UDP 没有握手，发一个探测包分不清「没人听」和「听了但按协议本来就不回」，
// 所以如实说「探不出来」，并给出人工确认的命令，而不是编一个假结论。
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
	if proto != "tcp" {
		out.Code = ProbeNoUDP
		out.Detail = "在守护进程那台机器上执行 " + portCheckHint("udp", port) + " 确认"
		return out
	}
	c, err := net.DialTimeout("tcp", target, probeTimeout)
	if err != nil {
		out.Code, out.Detail = probeFailure(err)
		return out
	}
	_ = c.Close()
	out.OK = true
	out.Code = ProbeOK
	out.Detail = "有进程在监听"
	return out
}

// ProbeEntry 探测一个已保存的入口该看哪个地址。
// 中继模式转给后台守护进程（target），直连模式守护进程自己占公网端口，
// 所以本机回环上的同一个端口号就是它。
func ProbeEntry(svc RelayService) []ProbeResult {
	out := make([]ProbeResult, 0, len(svc.Ports))
	for _, p := range svc.Ports {
		target := strings.TrimSpace(p.Target)
		if NormalizeMode(svc.Mode) == ModeDirect || target == "" {
			target = net.JoinHostPort("127.0.0.1", strconv.Itoa(p.Port))
		}
		out = append(out, ProbeBackend(p.Proto, target))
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
