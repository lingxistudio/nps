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

// Protocol 描述协议的控制面、数据面以及 nps 的承载能力。
//
// 展示文案有两套：Title / Scene / Backend / Notes 是中文原文，给 API 与 curl 用；
// 带 Key 后缀的是 languages.xml 里的词条 id，给后台页面用。后台的语言切换发生在
// 浏览器里（language.js 按 cookie 重写 [langtag] 元素），服务端渲染时拿不到当前语言，
// 所以页面只能输出词条 id，由前端填内容。
type Protocol struct {
	Name  string `json:"name"`
	Title string `json:"title"`
	// Scene 是一句话的适用场景，写给不知道该选哪个协议的人
	Scene string `json:"scene"`
	// Recommended 只标一个，后台把它排在前面并加推荐标记
	Recommended bool     `json:"recommended"`
	Backend     string   `json:"backend"`
	Transport   string   `json:"transport"`
	TunnelMode  string   `json:"tunnel_mode,omitempty"`
	Ports       []Port   `json:"ports"`
	Notes       []string `json:"notes"`

	TitleKey   string   `json:"-"`
	SceneKey   string   `json:"-"`
	BackendKey string   `json:"-"`
	NoteKeys   []string `json:"-"`
}

// socks5Port 是内置 SOCKS5 入口的默认端口，改端口可以直接改隧道
const socks5Port = 1080

// protocols 顺序即 API 返回顺序。socks5 排第一是因为它不需要边界机、
// 也不需要额外服务端，是这份表里唯一「nps 自己就能终结」的协议。
var protocols = []Protocol{
	{
		Name: "socks5", Title: "SOCKS5", Backend: "nps 内置",
		Scene:     "只想让浏览器或命令行借公网出口走 TCP，不装 VPN 客户端",
		Transport: TransportTunnel, TunnelMode: "tcp",
		Ports: []Port{
			{Proto: "tcp", Port: socks5Port, Purpose: "SOCKS5 代理入口"},
		},
		Notes: []string{
			"nps 自己就是 SOCKS5 服务端，同一端口还兼容 SOCKS4 / SOCKS4a，边界机不用装任何东西",
			"隧道 target 留空：npc 按客户端请求里的目标地址发起连接，出口就是该客户端所在的内网",
			"只承载 TCP，BIND 与 UDP ASSOCIATE 会被拒绝；需要 UDP 时改用 mode=udp 隧道",
		},
		TitleKey: "word-vpnsocks5", SceneKey: "info-vpnscenesocks5", BackendKey: "word-vpnbackendbuiltin",
		NoteKeys: []string{"info-vpnsocks5n1", "info-vpnsocks5n2", "info-vpnsocks5n3"},
	},
	{
		Name: "pptp", Title: "PPTP", Backend: "accel-pppd",
		Scene:     "只为了兼容十几年前的老设备，现在能不用就不用",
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
		TitleKey: "word-vpnpptp", SceneKey: "info-vpnscenepptp",
		NoteKeys: []string{"info-vpnpptpn1", "info-vpnpptpn2", "info-vpnpptpn3"},
	},
	{
		Name: "l2tp", Title: "L2TP/IPsec", Backend: "accel-pppd",
		Scene:     "手机、电视盒子这类只认 L2TP/IPSec 的设备要拨进来",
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
		TitleKey: "word-vpnl2tp", SceneKey: "info-vpnscenel2tp",
		NoteKeys: []string{"info-vpnl2tpn1", "info-vpnl2tpn2"},
	},
	{
		Name: "ipsec", Title: "IPsec（IKEv1 + PSK）", Backend: "strongSwan",
		Scene:     "两台服务器做站点到站点互联，不接个人客户端",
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
		TitleKey: "word-vpnipsec", SceneKey: "info-vpnsceneipsec",
		NoteKeys: []string{"info-vpnipsecn1", "info-vpnipsecn2", "info-vpnipsecn3"},
	},
	{
		Name: "ikev2", Title: "IKEv2（EAP / PSK）", Backend: "strongSwan",
		Scene:     "电脑和手机都要连，换 Wi-Fi 不断线，速度也最好",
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
		TitleKey: "word-vpnikev2", SceneKey: "info-vpnsceneikev2",
		NoteKeys: []string{"info-vpnikev2n1", "info-vpnikev2n2", "info-vpnikev2n3"},
	},
	{
		Name: "sstp", Title: "SSTP（TLS + PPP）", Backend: "accel-pppd",
		Scene:       "不知道选哪个就选它：Windows 自带客户端，只占 443 一个端口，最不容易被拦",
		Recommended: true,
		Transport:   TransportTunnel, TunnelMode: "tcp",
		Ports: []Port{
			{Proto: "tcp", Port: 443, Purpose: "SSTP over TLS"},
		},
		Notes: []string{
			"SSTP 就是 HTTPS 上的 PPP，是纯 TCP 字节流，mode=tcp 隧道直接透传",
			"TLS 由内网 SSTP 服务端终结，证书要写成客户端连的那个域名",
			"PPTP 被封或被 NAT 打断时，SSTP 是最省事的替代：客户端不用改系统，Windows 自带",
		},
		TitleKey: "word-vpnsstp", SceneKey: "info-vpnscenesstp",
		NoteKeys: []string{"info-vpnsstpn1", "info-vpnsstpn2", "info-vpnsstpn3"},
	},
}

// Protocols 返回协议能力表。调用方拿到的是副本，改不动包内状态。
func Protocols() []Protocol {
	out := make([]Protocol, len(protocols))
	for i, p := range protocols {
		out[i] = p
		out[i].Ports = append([]Port(nil), p.Ports...)
		out[i].Notes = append([]string(nil), p.Notes...)
		out[i].NoteKeys = append([]string(nil), p.NoteKeys...)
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
