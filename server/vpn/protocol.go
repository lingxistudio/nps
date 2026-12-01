package vpn

// nps 不实现 VPN 协议栈，这里换成「判定 + 生成配置」的路子：
//   - PPTP 的数据面是 GRE（IP 协议 47），IPsec 的数据面是 ESP（IP 协议 50），
//     两者都不是 TCP/UDP，隧道里没有能装下它们的封装格式；
//   - SSTP 是 TLS 上的 PPP（TCP 443）、IKEv2 是 UDP 500 + NAT-T 4500，
//     本来就是普通 TCP/UDP，nps 透传字节流即可，不需要解析协议。
//
// 所以一个协议要么能用隧道承载（给出隧道清单），要么必须在有公网地址的
// 边界机上终结（给出 accel-pppd / strongSwan 的配置与步骤）。
// 这样 PPTP/IPsec 能真正跑起来，而不是留一个收不到报文的假实现。

import "strings"

const (
	// TransportTunnel 报文是 TCP/UDP，可以由 nps 隧道把内网端口搬到公网
	TransportTunnel = "nps-tunnel"
	// TransportEdge 数据面不是 TCP/UDP，只能在有公网地址的边界机上终结
	TransportEdge = "edge-only"
)

// Port 是一个需要对外开放的端口；GRE 这类没有端口概念的协议 Port 为 0
type Port struct {
	Proto   string `json:"proto"`
	Port    int    `json:"port"`
	Purpose string `json:"purpose"`
}

// Protocol 描述协议的控制面、数据面以及 nps 的承载能力
type Protocol struct {
	Name       string   `json:"name"`
	Title      string   `json:"title"`
	Backend    string   `json:"backend"`
	Transport  string   `json:"transport"`
	TunnelMode string   `json:"tunnel_mode,omitempty"`
	Ports      []Port   `json:"ports"`
	Notes      []string `json:"notes"`
}

// protocols 顺序即 API 返回顺序，pptp 放第一个是因为它的限制最容易被误解
var protocols = []Protocol{
	{
		Name: "pptp", Title: "PPTP", Backend: "accel-pppd",
		Transport: TransportEdge,
		Ports: []Port{
			{Proto: "tcp", Port: 1723, Purpose: "控制连接"},
			{Proto: "gre", Port: 0, Purpose: "数据面（IP 协议 47，无端口）"},
		},
		Notes: []string{
			"数据面 GRE 是 IP 协议 47，既不是 TCP 也不是 UDP，隧道无法承载",
			"只能把 accel-pppd 放在有公网地址、上游放行 proto 47 的边界机上",
			"客户端在 NAT 后面时 GRE 常被丢弃，多客户端尤其明显；这种场景建议直接换 SSTP 或 IKEv2",
		},
	},
	{
		Name: "l2tp", Title: "L2TP/IPsec", Backend: "accel-pppd",
		Transport: TransportTunnel, TunnelMode: "udp",
		Ports: []Port{
			{Proto: "udp", Port: 1701, Purpose: "L2TP 隧道"},
			{Proto: "udp", Port: 500, Purpose: "IKE（IPsec 阶段一）"},
			{Proto: "udp", Port: 4500, Purpose: "NAT-T（ESP 封进 UDP）"},
		},
		Notes: []string{
			"裸 L2TP 不加密，必须配 IPsec；开了 NAT-T 后 ESP 走 UDP 4500，隧道才能透传",
			"IPsec 部分由 strongSwan 负责，accel-pppd 只管 L2TP/PPP 这一层",
		},
	},
	{
		Name: "ipsec", Title: "IPsec（IKEv1 + PSK）", Backend: "strongSwan",
		Transport: TransportEdge,
		Ports: []Port{
			{Proto: "udp", Port: 500, Purpose: "IKE"},
			{Proto: "esp", Port: 0, Purpose: "数据面（IP 协议 50，无端口）"},
		},
		Notes: []string{
			"原生 ESP 是 IP 协议 50，隧道载不动，需要边界机终结",
			"两端都开 forceencaps/NAT-T 后 ESP 会封进 UDP 4500，此时才可以用 mode=udp 隧道",
			"公网到公网的站点互联，优先用 IKEv2；IKEv1 主要留给老设备",
		},
	},
	{
		Name: "ikev2", Title: "IKEv2（EAP / PSK）", Backend: "strongSwan",
		Transport: TransportTunnel, TunnelMode: "udp",
		Ports: []Port{
			{Proto: "udp", Port: 500, Purpose: "IKE 协商"},
			{Proto: "udp", Port: 4500, Purpose: "NAT-T（ESP 封进 UDP）"},
		},
		Notes: []string{
			"IKE 与 ESP 都在 UDP 上，用两条 udp 隧道把 500、4500 都映射出来即可透传",
			"Windows / iOS / Android 默认支持 NAT-T，客户端不需要额外配置",
			"需要服务端证书，客户端连接的地址必须与证书 SAN 一致",
		},
	},
	{
		Name: "sstp", Title: "SSTP（TLS + PPP）", Backend: "accel-pppd",
		Transport: TransportTunnel, TunnelMode: "tcp",
		Ports: []Port{
			{Proto: "tcp", Port: 443, Purpose: "SSTP over TLS"},
		},
		Notes: []string{
			"SSTP 就是 HTTPS 上的 PPP，是纯 TCP 字节流，mode=tcp 隧道直接透传",
			"TLS 由内网 SSTP 服务端终结，证书要写成客户端连的那个域名",
			"PPTP 被封或被 NAT 打断时，SSTP 是最省事的替代：客户端不用改系统，Windows 自带",
		},
	},
}

// Protocols 返回协议能力表。调用方拿到的是副本，改不动包内状态。
func Protocols() []Protocol {
	out := make([]Protocol, len(protocols))
	for i, p := range protocols {
		out[i] = p
		out[i].Ports = append([]Port(nil), p.Ports...)
		out[i].Notes = append([]string(nil), p.Notes...)
	}
	return out
}

// Lookup 按名字取协议，名字不区分大小写
func Lookup(name string) (Protocol, bool) {
	name = strings.ToLower(strings.TrimSpace(name))
	for _, p := range protocols {
		if p.Name == name {
			return p, true
		}
	}
	return Protocol{}, false
}

// names 用于错误提示里列出可选协议
func names() []string {
	out := make([]string, 0, len(protocols))
	for _, p := range protocols {
		out = append(out, p.Name)
	}
	return out
}
