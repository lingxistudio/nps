package controllers

// VPN 服务页：把 /api/v1/vpn 的部署计划搬进后台。
//
// 之前只有 REST 接口，界面里完全看不到 PPTP/SSTP 这些东西，用户会以为
// nps 没有 VPN 能力。页面做三件事：
//  1. 列出五种协议的承载方式与端口要求（哪些能走隧道、哪些只能边界机终结）；
//  2. 填几个参数就生成 accel-pppd / strongSwan 的配置与操作步骤；
//  3. 可透传的协议直接给出「在 nps 上新建隧道」的链接，跳过去就是预填好的表单。
//
// 页面和接口一样只生成文本，不落盘、不起进程：写 /etc 和重启服务需要 root。

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"ehang.io/nps/server/vpn"
)

// defaultVpnProtocol 是打开页面时下拉框的默认项：SSTP 是 Windows 自带、
// 又能被 tcp 隧道透传的那一个，最不容易卡住。
const defaultVpnProtocol = "sstp"

type VpnController struct {
	BaseController
}

// vpnProtocolView 是模板用的协议视图：把 transport 常量翻成模板能直接判断的
// bool，把端口列表拼成一行文本，免得在模板里写 "nps-tunnel" 这种魔法字符串。
type vpnProtocolView struct {
	vpn.Protocol
	Capable   bool
	PortsText string
	Selected  bool
}

// vpnTunnelView 在隧道清单上补一个预填好的新建链接：
// 模板里拼 URL 要反复回到顶层数据，不如在这里算完。
type vpnTunnelView struct {
	vpn.TunnelSpec
	AddURL string
}

// Index 展示协议矩阵与生成表单；POST 时生成部署计划
func (s *VpnController) Index() {
	s.Data["menu"] = "vpn"
	s.SetInfo("vpn")
	// 计划里含账号密码与 PSK，只给管理员看
	if s.Data["isAdmin"] != true {
		s.error()
		return
	}
	req := vpn.Request{Protocol: defaultVpnProtocol}
	if s.Ctx.Request.Method == http.MethodPost {
		req = s.vpnRequest()
	}
	protocol := strings.ToLower(strings.TrimSpace(req.Protocol))
	if protocol == "" {
		protocol = defaultVpnProtocol
		req.Protocol = protocol
	}
	s.Data["protocols"] = protocolViews(protocol)
	s.Data["form"] = map[string]string{
		"protocol":    protocol,
		"public_host": req.PublicHost,
		"target":      req.Target,
		"pool":        req.Pool,
		"dns":         req.DNS,
		"cert_cn":     req.CertCN,
	}
	if s.Ctx.Request.Method != http.MethodPost {
		s.display()
		return
	}
	// 回填除密码与 PSK 之外的字段：密码倒写回 HTML 只会把明文留在页面源码里
	plan, err := vpn.BuildPlan(req)
	if err != nil {
		s.Data["err"] = err.Error()
		s.display()
		return
	}
	base := s.Data["web_base_url"].(string)
	tunnels := make([]vpnTunnelView, 0, len(plan.Tunnels))
	for _, t := range plan.Tunnels {
		tunnels = append(tunnels, vpnTunnelView{TunnelSpec: t, AddURL: tunnelAddURL(base, t)})
	}
	s.Data["plan"] = plan
	s.Data["plan_capable"] = plan.Transport == vpn.TransportTunnel
	s.Data["tunnels"] = tunnels
	s.display()
}

// vpnRequest 把表单读成部署计划请求
func (s *VpnController) vpnRequest() vpn.Request {
	return vpn.Request{
		Protocol:   s.GetString("protocol"),
		PublicHost: strings.TrimSpace(s.GetString("public_host")),
		Target:     strings.TrimSpace(s.GetString("target")),
		Pool:       strings.TrimSpace(s.GetString("pool")),
		DNS:        strings.TrimSpace(s.GetString("dns")),
		PSK:        s.GetString("psk"),
		CertCN:     strings.TrimSpace(s.GetString("cert_cn")),
		Users:      parseVpnUsers(s.GetString("users")),
	}
}

// protocolViews 包一层展示用的字段，顺序沿用 vpn.Protocols；current 用于标记下拉框选中项
func protocolViews(current string) []vpnProtocolView {
	list := vpn.Protocols()
	out := make([]vpnProtocolView, 0, len(list))
	for _, p := range list {
		out = append(out, vpnProtocolView{
			Protocol:  p,
			Capable:   p.Transport == vpn.TransportTunnel,
			PortsText: portsText(p.Ports),
			Selected:  p.Name == current,
		})
	}
	return out
}

// portsText 把端口列表拼成 "udp/500, udp/4500"；GRE/ESP 没有端口，只显示协议名
func portsText(ports []vpn.Port) string {
	parts := make([]string, 0, len(ports))
	for _, p := range ports {
		if p.Port == 0 {
			parts = append(parts, strings.ToUpper(p.Proto))
			continue
		}
		parts = append(parts, p.Proto+"/"+strconv.Itoa(p.Port))
	}
	return strings.Join(parts, ", ")
}

// tunnelAddURL 生成预填好的新建隧道链接，跳过去就是填好 mode/port/target 的表单
func tunnelAddURL(base string, t vpn.TunnelSpec) string {
	q := url.Values{}
	q.Set("type", t.Mode)
	q.Set("port", strconv.Itoa(t.Port))
	q.Set("target", t.Target)
	q.Set("remark", t.Remark)
	return strings.TrimRight(base, "/") + "/index/add?" + q.Encode()
}

// parseVpnUsers 解析「一行一个账号」的文本，格式 `用户名:密码` 或 `用户名 密码`。
// 格式不对的行保留用户名、密码留空，交给 BuildPlan 报「账号需要用户名和密码」，
// 免得在这里再造一套错误信息。
func parseVpnUsers(raw string) []vpn.User {
	var out []vpn.User
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		var name, pass string
		if i := strings.IndexAny(line, " \t:"); i >= 0 {
			name, pass = line[:i], strings.TrimSpace(line[i+1:])
		} else {
			name = line
		}
		out = append(out, vpn.User{Name: strings.TrimSpace(name), Password: pass})
	}
	return out
}
