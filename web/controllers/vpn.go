package controllers

// VPN 后台：概览 / 账号 / 在线客户端 / 部署计划。
//
// 原来是一个页面把协议矩阵、生成表单、生成结果全堆在一起，配置项一多就找不到入口，
// 因此拆成四块共用左侧导航。页面上的会话与流量来自边界机的上报（server/vpn/accounting.go），
// nps 不主动去连 accel-ppp / strongSwan。

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"ehang.io/nps/server/vpn"
	"github.com/astaxie/beego"
)

// defaultVpnProtocol 是部署页默认选中的协议：SSTP 是 Windows 自带、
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

// vpnAccountRow 是账号表的一行。密码不回显，只留长度用于「已设置」提示。
type vpnAccountRow struct {
	Id        int
	Name      string
	Protocol  string // 空表示通用
	Remark    string
	Disabled  bool
	CreatedAt string
	RxBytes   int64
	TxBytes   int64
	Password  int
}

// vpnPlanForm 回填部署表单。psk 与上报密钥不回填：倒写回 HTML 等于把明文留在源码里。
// pool / dns 直接给默认值，部署页就不再需要用户先懂什么 CIDR。
type vpnPlanForm struct {
	Protocol   string
	PublicHost string
	Target     string
	Pool       string
	DNS        string
	CertCN     string
	ReportURL  string
}

// vpnFileView 给配置文件补一个编号：模板里复制按钮要能对上对应的 pre
type vpnFileView struct {
	Index   int
	Path    string
	Content string
}

// Index 是概览：KPI + 协议承载矩阵
func (s *VpnController) Index() {
	if !s.vpnGuard("overview") {
		return
	}
	store := vpn.GetStore()
	total, enabled, historyRx, historyTx := store.Stats()
	online, liveRx, liveTx := vpn.GetSessions().Totals()
	s.Data["account_total"] = total
	s.Data["account_enabled"] = enabled
	s.Data["history_rx"] = historyRx
	s.Data["history_tx"] = historyTx
	s.Data["online"] = online
	s.Data["live_rx"] = liveRx
	s.Data["live_tx"] = liveTx
	// 四步引导里的第 1、4 步能不能打勾，取决于有没有账号、有没有配 api_key
	s.Data["api_key_set"] = beego.AppConfig.String("api_key") != ""
	s.Data["protocols"] = protocolViews("")
	s.display()
}

// Accounts 是账号管理：新增、启停、改密码、删除
func (s *VpnController) Accounts() {
	if !s.vpnGuard("accounts") {
		return
	}
	s.renderAccounts("", s.GetBoolNoErr("saved"))
}

// AccountSave 新增账号
func (s *VpnController) AccountSave() {
	if !s.vpnGuard("accounts") {
		return
	}
	if s.Ctx.Request.Method != http.MethodPost {
		s.redirectAccounts(false)
		return
	}
	_, err := vpn.GetStore().Add(s.GetString("name"), s.GetString("password"),
		s.GetString("protocol"), s.GetString("remark"))
	if err != nil {
		s.renderAccounts(err.Error(), false)
		return
	}
	s.redirectAccounts(true)
}

// AccountToggle 启用 / 停用账号：停用后生成配置不会再带上它
func (s *VpnController) AccountToggle() {
	if !s.vpnGuard("accounts") {
		return
	}
	if err := vpn.GetStore().SetDisabled(s.GetIntNoErr("id"), s.GetBoolNoErr("disabled")); err != nil {
		s.renderAccounts(err.Error(), false)
		return
	}
	s.redirectAccounts(true)
}

// AccountPassword 改密码。已建立的会话不受影响，下次拨号用新密码。
func (s *VpnController) AccountPassword() {
	if !s.vpnGuard("accounts") {
		return
	}
	if err := vpn.GetStore().SetPassword(s.GetIntNoErr("id"), s.GetString("password")); err != nil {
		s.renderAccounts(err.Error(), false)
		return
	}
	s.redirectAccounts(true)
}

// AccountDelete 删除账号
func (s *VpnController) AccountDelete() {
	if !s.vpnGuard("accounts") {
		return
	}
	if err := vpn.GetStore().Delete(s.GetIntNoErr("id")); err != nil {
		s.renderAccounts(err.Error(), false)
		return
	}
	s.redirectAccounts(true)
}

// Clients 是在线客户端页。表格由页面里的 JS 定时拉 /vpn/sessions 填充，
// 局部刷新，不会把整页重绘一遍。
func (s *VpnController) Clients() {
	if !s.vpnGuard("clients") {
		return
	}
	online, liveRx, liveTx := vpn.GetSessions().Totals()
	s.Data["online"] = online
	s.Data["live_rx"] = liveRx
	s.Data["live_tx"] = liveTx
	s.Data["idle_seconds"] = int(vpn.SessionIdleWindow() / time.Second)
	s.display()
}

// Sessions 给页面用的 JSON：在线会话与流量
func (s *VpnController) Sessions() {
	if !s.vpnGuard("clients") {
		return
	}
	store := vpn.GetSessions()
	online, rx, tx := store.Totals()
	s.Data["json"] = map[string]interface{}{
		"online":   online,
		"rx_bytes": rx,
		"tx_bytes": tx,
		"sessions": store.List(),
		"server":   time.Now().Unix(),
	}
	s.ServeJSON()
}

// Plan 生成部署计划：GET 出表单，POST 出隧道清单与配置文件
func (s *VpnController) Plan() {
	if !s.vpnGuard("plan") {
		return
	}
	protocol := defaultVpnProtocol
	form := vpnPlanForm{
		Protocol:  protocol,
		Pool:      vpn.DefaultPool,
		DNS:       vpn.DefaultDNS,
		ReportURL: s.defaultReportURL(),
	}
	reportKey := ""
	reportSource := ""
	if s.Ctx.Request.Method == http.MethodPost {
		form = vpnPlanForm{
			Protocol:   strings.ToLower(strings.TrimSpace(s.GetString("protocol"))),
			PublicHost: strings.TrimSpace(s.GetString("public_host")),
			Target:     strings.TrimSpace(s.GetString("target")),
			Pool:       strings.TrimSpace(s.GetString("pool")),
			DNS:        strings.TrimSpace(s.GetString("dns")),
			CertCN:     strings.TrimSpace(s.GetString("cert_cn")),
			ReportURL:  strings.TrimSpace(s.GetString("report_url")),
		}
		if form.Protocol == "" {
			form.Protocol = protocol
		}
		if form.Pool == "" {
			form.Pool = vpn.DefaultPool
		}
		if form.DNS == "" {
			form.DNS = vpn.DefaultDNS
		}
		if form.ReportURL == "" {
			form.ReportURL = s.defaultReportURL()
		}
		protocol = form.Protocol
		reportKey = strings.TrimSpace(s.GetString("report_key"))
		if reportKey != "" {
			reportSource = "form"
		}
	}
	if reportKey == "" {
		// 没填就用后台已经配好的 api_key：省掉「去设置页抄一遍再改脚本」这一步
		if key := strings.TrimSpace(beego.AppConfig.String("api_key")); key != "" {
			reportKey, reportSource = key, "config"
		}
	}
	s.Data["form"] = form
	s.Data["protocols"] = protocolViews(protocol)
	s.Data["store_users"] = len(vpn.GetStore().Users(protocol))
	s.Data["report_source"] = reportSource
	s.Data["api_key_set"] = beego.AppConfig.String("api_key") != ""
	if s.Ctx.Request.Method != http.MethodPost {
		s.display()
		return
	}

	users := parseVpnUsers(s.GetString("users"))
	if len(users) == 0 {
		// 留空就用账号管理里的启用账号，避免两边各维护一份
		users = vpn.GetStore().Users(protocol)
	}
	if len(users) == 0 && protocol != "socks5" {
		// BuildPlan 也会报错，但它是给接口用的英文提示；这里给一条能直接照做的
		s.Data["err"] = "还没有可用账号：先到「账号管理」加一个拨号账号（密码至少 8 位），再回来生成计划"
		s.display()
		return
	}
	plan, err := vpn.BuildPlan(vpn.Request{
		Protocol:   protocol,
		PublicHost: form.PublicHost,
		Target:     form.Target,
		Pool:       form.Pool,
		DNS:        form.DNS,
		PSK:        s.GetString("psk"),
		CertCN:     form.CertCN,
		Users:      users,
		ReportURL:  form.ReportURL,
		ReportKey:  reportKey,
	})
	if err != nil {
		s.Data["err"] = err.Error()
		s.display()
		return
	}
	base := s.vpnBase()
	tunnels := make([]vpnTunnelView, 0, len(plan.Tunnels))
	for _, t := range plan.Tunnels {
		tunnels = append(tunnels, vpnTunnelView{TunnelSpec: t, AddURL: tunnelAddURL(base, t)})
	}
	s.Data["plan"] = plan
	s.Data["plan_capable"] = plan.Transport == vpn.TransportTunnel
	s.Data["tunnels"] = tunnels
	s.Data["plan_files"] = planFiles(plan.Files)
	s.display()
}

func planFiles(files []vpn.ConfigFile) []vpnFileView {
	out := make([]vpnFileView, 0, len(files))
	for i, f := range files {
		out = append(out, vpnFileView{Index: i, Path: f.Path, Content: f.Content})
	}
	return out
}

// vpnGuard 做权限判断并设置导航状态。部署页与账号页都含明文口令，只给管理员看。
func (s *VpnController) vpnGuard(tab string) bool {
	s.Data["menu"] = "vpn"
	s.Data["vpnTab"] = tab
	s.SetInfo("vpn")
	if s.Data["isAdmin"] != true {
		s.error()
		return false
	}
	return true
}

func (s *VpnController) vpnBase() string {
	return beego.AppConfig.String("web_base_url")
}

func (s *VpnController) redirectAccounts(saved bool) {
	target := s.vpnBase() + "/vpn/accounts"
	if saved {
		target += "?saved=1"
	}
	s.Redirect(target, 302)
}

func (s *VpnController) renderAccounts(errMsg string, saved bool) {
	list := vpn.GetStore().List()
	rows := make([]vpnAccountRow, 0, len(list))
	for _, a := range list {
		rows = append(rows, vpnAccountRow{
			Id:        a.Id,
			Name:      a.Name,
			Protocol:  a.Protocol,
			Remark:    a.Remark,
			Disabled:  a.Disabled,
			CreatedAt: time.Unix(a.CreatedAt, 0).Format("2006-01-02 15:04"),
			RxBytes:   a.RxBytes,
			TxBytes:   a.TxBytes,
			Password:  len(a.Password),
		})
	}
	s.Data["accounts"] = rows
	s.Data["err"] = errMsg
	s.Data["saved"] = saved
	s.Data["protocols"] = protocolViews("")
	// 这些写操作的方法名不是模板名（accountsave / accountdelete …），
	// 必须显式指定模板，否则 beego 会去找 vpn/accountsave.html 并抛错
	s.display("vpn/accounts")
}

// defaultReportURL 用当前访问地址预填上报地址：管理员通常就是从公网地址进的，
// 边界机也就能访问到同一个地址。
func (s *VpnController) defaultReportURL() string {
	host := strings.TrimSpace(s.Ctx.Request.Host)
	if host == "" {
		return ""
	}
	if strings.HasPrefix(host, "http://") || strings.HasPrefix(host, "https://") {
		return host
	}
	return "http://" + host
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
