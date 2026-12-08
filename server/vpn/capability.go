package vpn

// 能力判定层：某个协议在某种拓扑下能不能由 nps 提供、要开哪些端口、不能开的原因。
//
// 单独成文件是因为这一层与数据面（relay.go）的失效方式完全不同：relay.go 只管把
// 字节从公网端口转到守护进程，它不关心「这件事该不该由 nps 做」。而后台开关、
// 部署计划、启动恢复、后端探测都要回答同一个问题，判据分散在几处就会各说各话——
// 0.36.0 到 0.36.5 那一串「页面显示已启用、实际没在监听」正是 Restore 与 Save
// 判据不一致造成的。现在两边都走 evaluate()，只有它能改判据。

import (
	"fmt"
	"runtime"
	"strconv"
	"strings"

	"github.com/astaxie/beego"
)

// relayBackendOffset 是转发目标端口的默认偏移：nps 占公网 443，accel-pppd 就别再抢 443。
const relayBackendOffset = 10000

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

// npsOwnPorts 列出 nps 自己已经在监听的端口。VPN 入口跟它们撞上就会「页面显示已启用、
// 但流量被 nps 自己的域名代理 / 后台接管」，Windows 上两边还能双双 bind 成功，
// 是最难查的一类故障，所以在启用前就拦下来。
func npsOwnPorts() map[int]string {
	out := make(map[int]string)
	add := func(key, label string, extra int) {
		v := strings.TrimSpace(beego.AppConfig.String(key))
		if v == "" {
			return
		}
		base, err := strconv.Atoi(v)
		if err != nil || base <= 0 {
			return
		}
		for i := 0; i <= extra; i++ {
			out[base+i] = label
		}
	}
	add("web_port", "后台管理 web_port", 0)
	add("http_proxy_port", "域名代理 http_proxy_port", 0)
	add("https_proxy_port", "域名代理 https_proxy_port", 0)
	add("bridge_port", "客户端接入 bridge_port", 0)
	// p2p 会占用 p2p_port ~ p2p_port+2 三个 UDP 端口
	add("p2p_port", "p2p_port", 2)
	return out
}

// ownPortConflict 说明这批端口里哪个和 nps 自己撞了，没撞返回空串。
// 提示必须给出两条都能立刻照做的路：改端口，或者把占用它的那项配置留空。
// 只说「端口冲突」的话，用户不知道该去改哪一行。
func ownPortConflict(protocol string, ports []RelayPort) string {
	own := npsOwnPorts()
	for _, p := range ports {
		label, ok := own[p.Port]
		if !ok {
			continue
		}
		// SSTP 只有 443 可用：Windows / iOS / Android 自带的 SSTP 客户端固定连 443，
		// 界面上没有端口设置项（要连非标准端口得在客户端做 netsh interface portproxy）。
		// 所以不能建议「改成 1443」——照做之后客户端根本连不上，只会更费解。
		if protocol == "sstp" && p.Port == 443 {
			return fmt.Sprintf("sstp 只能用 443：Windows 自带的 SSTP 客户端固定连 443，没有改端口的设置项。"+
				"请把配置里的 %s 留空并重启 nps，把 443 让给 accel-pppd（实测这条是唯一直通的做法）", label)
		}
		suggest := p.Port + 1000
		if suggest > 65535 {
			suggest = p.Port - 1000
		}
		return fmt.Sprintf("%s 想监听 %d，但这个端口已被 nps 自己占用（%s）。"+
			"两种改法选一种：① 把上面那个端口改成 %d（客户端就连 你的域名:%d）；"+
			"② 把配置里的 %s 留空并重启 nps",
			protocol, p.Port, label, suggest, suggest, label)
	}
	return ""
}

// outcome 是 evaluate 对一条入口的结论。
type outcome struct {
	// Protocol / Mode 是归一化后的协议名与拓扑
	Protocol string
	Mode     string
	// Known 表示这个协议还在协议表里（升级删掉的协议会是 false）
	Known bool
	// Ports 是规范化后的端口表：直连模式下 Target 一律清空
	Ports []RelayPort
	// Block 是「这条入口不该被启用」的原因，空串表示协议与拓扑的组合本身合法
	Block string
	// Conflict 是「端口和 nps 自己撞了」的说明，空串表示没撞
	Conflict string
}

// Runnable 表示协议 + 拓扑的组合允许由 nps 提供，与端口是否冲突无关
func (o outcome) Runnable() bool { return o.Block == "" }

// Startable 表示可以真的去起监听：既要合法，端口也不能和 nps 自己撞上
func (o outcome) Startable() bool { return o.Runnable() && o.Conflict == "" }

// evaluate 给出一条服务端 VPN 入口的处置结论。
//
// Save 与 Restore 必须共用这一份判据。两边各判各的，就会出现「页面显示已启用、
// 实际没在监听」：0.36.0 允许给 IKEv2 点启用，0.36.5 才在 Restore 里补上禁用，
// 中间每一次启动都会去抢 UDP 500 并报 bind 失败。
//
// 判定顺序是有讲究的：先看协议与拓扑，再看端口。TestServiceStoreRejectsEdgeOnly
// 传的是空端口列表，期望拿到的是「不能中继」的原因，而不是「没有端口」。
func evaluate(svc RelayService) outcome {
	o := outcome{
		Protocol: strings.ToLower(strings.TrimSpace(svc.Protocol)),
		Mode:     NormalizeMode(svc.Mode),
		Ports:    append([]RelayPort(nil), svc.Ports...),
	}
	if o.Mode == ModeDirect {
		// 直连没有「转发到」这一层，留着旧的 target 只会让人以为还在中继
		for i := range o.Ports {
			o.Ports[i].Target = ""
		}
	}
	p, ok := Lookup(o.Protocol)
	if !ok {
		o.Block = "unsupported vpn protocol: " + o.Protocol
		return o
	}
	o.Known = true
	if o.Mode == ModeDirect {
		if !CanDirect(p) {
			o.Block = directBlockReason(p)
			return o
		}
	} else if !CanRelay(p) {
		o.Block = relayBlockReason(p)
		return o
	}
	if len(o.Ports) == 0 {
		o.Block = "no port to listen on"
		return o
	}
	o.Conflict = ownPortConflict(o.Protocol, o.Ports)
	return o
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

// portCheckHint 给出当前系统上查「谁占着这个端口」的命令。
//
// 返回的是命令行原文，会被原样渲染到后台页面上（中英文界面都显示同一份），
// 所以只能是纯命令，不能夹中文说明——否则英文界面会冒出中文句子。
// 真正的说明走 languages.xml 的词条。
func portCheckHint(proto string, port int) string {
	if runtime.GOOS == "windows" {
		return fmt.Sprintf("netstat -ano -p %s | findstr :%d", proto, port)
	}
	flag := "lnt"
	if proto == "udp" {
		flag = "lnu"
	}
	return fmt.Sprintf("ss -%sp | grep :%d", flag, port)
}
