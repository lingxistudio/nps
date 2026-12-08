package controllers

// VPN 后台：概览 / 账号 / 在线客户端 / 部署计划。
//
// 原来是一个页面把协议矩阵、生成表单、生成结果全堆在一起，配置项一多就找不到入口，
// 因此拆成四块共用左侧导航。页面上的会话与流量来自边界机的上报（server/vpn/accounting.go），
// nps 不主动去连 accel-ppp / strongSwan。

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"ehang.io/nps/lib/file"
	"ehang.io/nps/server"
	"ehang.io/nps/server/tool"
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

// vpnClientOption 是「目标客户端」下拉的一项。隧道本身只是公网端口，
// 流量最后要由某个 npc 转到内网，所以建隧道前必须先有这个节点。
type vpnClientOption struct {
	Id       int
	Label    string
	Selected bool
}

// vpnTunnelResult 是一键创建的结果行：created / exists / failed
type vpnTunnelResult struct {
	Mode   string
	Port   int
	State  string
	Detail string
}

// vpnCreateView 是一键创建的汇总，模板只读这一个字段
type vpnCreateView struct {
	Results []vpnTunnelResult
	Created int
	Exists  int
	Failed  int
	Err     string
}

// vpnRelayPortRow 是「转发到」列里的一行输入：一个公网端口对应一个转发目标。
// 多端口协议（L2TP / IKEv2）必须一行一个，塞进单个 input 会丢掉换行。
type vpnRelayPortRow struct {
	Port   int
	Target string
}

// vpnServiceRow 是服务端 VPN 入口页的一行：协议、默认端口、当前是否在监听、
// 以及这条入口累计经过的连接数与上下行字节。
type vpnServiceRow struct {
	Protocol  string
	Title     string
	TitleKey  string
	Scene     string
	SceneKey  string
	Backend   string
	PortsText string
	Ports     []vpn.RelayPort
	PortRows  []vpnRelayPortRow
	// CanRelay / CanDirect 决定这一行能给哪几种拓扑；
	// 两者都 false（目前只有 SOCKS5）时这一行没有启用表单，只给原因。
	CanRelay  bool
	CanDirect bool
	HasMode   bool
	Mode      string
	Direct    bool
	// BlockKey 是这一行完全没有启用表单时的原因词条（目前只有 SOCKS5）
	BlockKey string
	// RelayWarnKey 是「拓扑选到中继时」的就地警告词条，只有能直连、不能中继的协议才有
	RelayWarnKey string
	Enabled      bool
	Running      bool
	ProbeOK      bool
	ProbeCode    string
	ProbeAddr    string
	// ProbeCmd 是查占用命令原文（中英文界面都照原样显示，所以可以直接渲染）
	ProbeCmd string
	// DaemonKey 是该协议守护进程的提示词条，探测不通时告诉用户该装/该起哪个服务
	DaemonKey string
	// Env 是本机守护进程环境快照：装没装、能不能一键部署、服务是不是在跑
	Env vpn.HostEnv
	// EnvKey 是本机不满足一键部署条件时的原因词条（非 Linux / 非 root / 没有 systemd）
	EnvKey string
	// Deploy 是最近一次一键部署的进度，没有跑过时为 nil
	Deploy  *vpn.DeployTask
	Conns   int64
	RxBytes int64
	TxBytes int64
}

// serviceEntry 把一行和它的原始配置绑在一起。
// 后端探测要用到 RelayService，而探测要等所有行都拼完才能并发跑，
// 所以行建好之后不能只留 vpnServiceRow。
type serviceEntry struct {
	row vpnServiceRow
	svc vpn.RelayService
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
	Mode       string
	Direct     bool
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

// Services 是服务端 VPN 入口页：nps 自己监听公网端口，把流量转给本机守护进程。
// 这条路不需要 npc，也不需要建隧道——VPN 是服务端提供的功能。
func (s *VpnController) Services() {
	if !s.vpnGuard("services") {
		return
	}
	s.renderServices("", s.GetBoolNoErr("saved"))
}

// ServiceSave 启用 / 停用某个协议的服务端入口。
// 端口与目标从表单拿；留空即用协议默认端口与「本机端口+10000」。
func (s *VpnController) ServiceSave() {
	if !s.vpnGuard("services") {
		return
	}
	if s.Ctx.Request.Method != http.MethodPost {
		s.Redirect(s.vpnBase()+"/vpn/services", 302)
		return
	}
	protocol := strings.ToLower(strings.TrimSpace(s.GetString("protocol")))
	mode := vpn.NormalizeMode(s.GetString("mode"))
	enabled := s.GetString("enabled") == "1"
	ports, err := parseRelayPorts(protocol, s.GetStrings("port"), s.GetStrings("target"), s.GetString("targets"))
	if err != nil {
		s.renderServices(err.Error(), false)
		return
	}
	if err := vpn.GetServices().Save(protocol, ports, enabled, mode); err != nil {
		s.renderServices(err.Error(), false)
		return
	}
	s.Redirect(s.vpnBase()+"/vpn/services?saved=1", 302)
}

// ServiceRemove 停掉监听并删掉配置
func (s *VpnController) ServiceRemove() {
	if !s.vpnGuard("services") {
		return
	}
	if err := vpn.GetServices().Remove(s.GetString("protocol")); err != nil {
		s.renderServices(err.Error(), false)
		return
	}
	s.Redirect(s.vpnBase()+"/vpn/services?saved=1", 302)
}

// ServiceDeploy 一键装好并启动后端守护进程，然后把入口记为已启用（直连）。
//
// 为什么要有这个按钮：部署计划给的那三段安装命令仍然要用户自己贴进终端，
// 实测最常见的结局是 apt 报 Unable to locate package 之后就停在那里，
// 后台一直显示「连接被拒绝」——因为确实没有进程在监听。装包与编译要几分钟，
// 所以这里只起后台任务，进度由 ServiceDeployStatus 轮询。
func (s *VpnController) ServiceDeploy() {
	if !s.vpnGuard("services") {
		return
	}
	if s.Ctx.Request.Method != http.MethodPost {
		s.Redirect(s.vpnBase()+"/vpn/services", 302)
		return
	}
	protocol := strings.ToLower(strings.TrimSpace(s.GetString("protocol")))
	p, ok := vpn.Lookup(protocol)
	if !ok {
		s.renderServices("unsupported vpn protocol: "+protocol, false)
		return
	}
	// 一键部署只装本机守护进程。中继模式要求守护进程绑在「端口+10000」上，
	// 那台机器多半不在这台主机上，装在本机没有意义。
	if vpn.NormalizeMode(s.GetString("mode")) != vpn.ModeDirect {
		s.renderServices("one-click deploy installs the daemon on this host only, switch the topology to direct", false)
		return
	}
	if env := vpn.InspectBackend(protocol); env.Block != "" {
		// 前置条件不满足时那一行已经写了原因，不必再补一条
		s.renderServices("", false)
		return
	}
	files, err := s.deployConf(protocol)
	if err != nil {
		s.renderServices(err.Error(), false)
		return
	}
	if _, err := vpn.StartDeploy(protocol, files); err != nil {
		var blocked *vpn.EnvBlockedError
		if errors.As(err, &blocked) {
			s.renderServices("", false)
			return
		}
		s.renderServices(err.Error(), false)
		return
	}
	// 用户点的是「启用」，入口状态先落下来；守护进程还没起来时探测会如实显示
	// 端口以这一行已配置的为准：SSTP 的默认 443 往往被域名代理占着，
	// 用默认值保存会出现「配置写在 1443、页面显示 443」的错位
	ports := vpn.DirectPorts(p)
	if svc, ok := vpn.GetServices().Get(protocol); ok && len(svc.Ports) > 0 {
		ports = svc.Ports
	}
	if err := vpn.GetServices().Save(protocol, ports, true, vpn.ModeDirect); err != nil {
		s.renderServices(err.Error(), false)
		return
	}
	s.renderServices("", false)
}

// ServiceDeployStatus 返回某协议最近一次部署的进度，页面轮询它刷新步骤状态
func (s *VpnController) ServiceDeployStatus() {
	if !s.vpnGuard("services") {
		return
	}
	protocol := strings.ToLower(strings.TrimSpace(s.GetString("protocol")))
	task, ok := vpn.LastDeploy(protocol)
	if !ok {
		s.Data["json"] = map[string]interface{}{"found": false}
		s.ServeJSON()
		return
	}
	s.Data["json"] = task
	s.ServeJSON()
}

// deployConf 生成要写到守护进程的配置文件内容。
// 账号取自「账号管理」里对该协议有效的那些：部署一个连不上任何账号的服务没有意义。
func (s *VpnController) deployConf(protocol string) ([]vpn.ConfigFile, error) {
	users := s.deployUsers(protocol)
	if len(users) == 0 {
		return nil, errors.New("先到「账号管理」添加一个该协议的账号，配置里要有账号才能拨号")
	}
	plan, err := vpn.BuildPlan(vpn.Request{
		Protocol:       protocol,
		Mode:           vpn.ModeDirect,
		PublicHost:     s.deployPublicHost(),
		Pool:           vpn.DefaultPool,
		DNS:            vpn.DefaultDNS,
		Users:          users,
		ListenPort:     s.deployPort(protocol),
		ExtraProtocols: s.deployExtraProtocols(protocol),
		ReportURL:      s.defaultReportURL(),
		ReportKey:      beego.AppConfig.String("api_key"),
	})
	if err != nil {
		return nil, err
	}
	out := make([]vpn.ConfigFile, 0, len(plan.Files))
	for _, f := range plan.Files {
		// 只落守护进程要读的那几个：主配置、账号表、会话上报脚本
		if f.Path == vpn.AccelConfPath || f.Path == vpn.AccelSecretsPath ||
			strings.HasPrefix(f.Path, "/usr/local/bin/nps-vpn-") {
			out = append(out, f)
		}
	}
	if len(out) == 0 {
		return nil, errors.New(protocol + " 没有可一键部署的后端配置文件")
	}
	return out, nil
}

// deployExtraProtocols 找出同机其它已启用的 accel 协议（pptp / l2tp / sstp）。
// accel-pppd 只有一份配置，部署一个协议时若不带其它协议，会把它们的段冲掉。
func (s *VpnController) deployExtraProtocols(current string) []string {
	var out []string
	for _, svc := range vpn.GetServices().List() {
		if !svc.Enabled || svc.Protocol == current {
			continue
		}
		if vpn.NormalizeMode(svc.Mode) != vpn.ModeDirect {
			continue
		}
		if p, ok := vpn.Lookup(svc.Protocol); ok && p.Backend == "accel-pppd" {
			out = append(out, svc.Protocol)
		}
	}
	return out
}

// deployPort 取这一行已配置的端口；没有配置时返回 0，由协议默认端口兜底
func (s *VpnController) deployPort(protocol string) int {
	if svc, ok := vpn.GetServices().Get(protocol); ok && len(svc.Ports) > 0 && svc.Ports[0].Port > 0 {
		return svc.Ports[0].Port
	}
	return 0
}

// deployUsers 取对该协议有效的账号（Protocol 为空表示通用）
func (s *VpnController) deployUsers(protocol string) []vpn.User {
	var out []vpn.User
	for _, a := range vpn.GetStore().List() {
		if a.Disabled {
			continue
		}
		if a.Protocol != "" && a.Protocol != protocol {
			continue
		}
		out = append(out, vpn.User{Name: a.Name, Password: a.Password})
	}
	return out
}

// deployPublicHost 从当前访问地址取主机名，作为配置里的 public_host。
// 留空会让 BuildPlan 回落成 vpn.example.com 占位值，证书与客户端提示都会跟着错。
func (s *VpnController) deployPublicHost() string {
	host := strings.TrimSpace(s.Ctx.Request.Host)
	if h, _, err := net.SplitHostPort(host); err == nil {
		return h
	}
	return host
}

// parseRelayPorts 读「公网端口 + 转发目标」两列输入（每个端口一行，同名多值）。
// 端口留空用协议默认值，目标留空用 DefaultTarget(port)；端口不限于协议表里的那些：
// 443 常被 nginx 或 nps 自己的域名代理占着，管理员得能换口。
//
// legacy 兼容旧版的单串 "port=host:port"。它在多端口协议上一定会坏：那个串里
// 带换行，而浏览器的单行 input 会吃掉换行，两行粘成
// "500=127.0.0.1:105004500=127.0.0.1:14500"，于是启用了却报 invalid target。
// 这里遇到多个 "=" 就直接给出能照做的错误，而不是拼出一个非法地址再让底层报英文。
func parseRelayPorts(protocol string, portRaw, targetRaw []string, legacy string) ([]vpn.RelayPort, error) {
	var declared []vpn.RelayPort
	title := protocol
	if p, ok := vpn.Lookup(protocol); ok {
		declared = vpn.RelayPorts(p)
		title = p.Title
	}
	if strings.Count(legacy, "=") > 1 {
		return nil, fmt.Errorf("%s 有多个端口，请每个端口单独一行填「公网端口」和「转发目标」，"+
			"不要把多个 port=host:port 拼在一起", title)
	}
	if len(portRaw) == 0 && strings.TrimSpace(legacy) != "" {
		if i := strings.Index(legacy, "="); i >= 0 {
			portRaw = []string{strings.TrimSpace(legacy[:i])}
			targetRaw = []string{strings.TrimSpace(legacy[i+1:])}
		} else {
			portRaw = []string{strings.TrimSpace(legacy)}
		}
	}
	if len(portRaw) == 0 && len(targetRaw) == 0 {
		return declared, nil
	}

	total := len(portRaw)
	if len(targetRaw) > total {
		total = len(targetRaw)
	}
	out := make([]vpn.RelayPort, 0, total)
	seen := make(map[int]bool, total)
	for i := 0; i < total; i++ {
		portText := strings.TrimSpace(at(portRaw, i))
		target := strings.TrimSpace(at(targetRaw, i))
		if portText == "" && target == "" {
			continue
		}
		def := vpn.RelayPort{}
		if i < len(declared) {
			def = declared[i]
		}
		port := def.Port
		if portText != "" {
			v, err := strconv.Atoi(portText)
			if err != nil || v <= 0 || v > 65535 {
				return nil, fmt.Errorf("%s 第 %d 行的端口「%s」不是 1-65535 之间的数字", title, i+1, portText)
			}
			port = v
		}
		if port == 0 {
			return nil, fmt.Errorf("%s 第 %d 行没有填端口", title, i+1)
		}
		if seen[port] {
			return nil, fmt.Errorf("%s 的端口 %d 填了两次，一个端口只能对应一个目标", title, port)
		}
		seen[port] = true

		proto := def.Proto
		if proto == "" {
			proto = "tcp"
			if len(declared) > 0 {
				proto = declared[0].Proto
			}
		}
		if target == "" {
			target = vpn.DefaultTarget(port)
		}
		if _, _, err := net.SplitHostPort(target); err != nil {
			return nil, fmt.Errorf("%s 的端口 %d 转发目标「%s」不合法，应形如 127.0.0.1:%d",
				title, port, target, port+10000)
		}
		out = append(out, vpn.RelayPort{Proto: proto, Port: port, Target: target})
	}
	if len(out) == 0 {
		return declared, nil
	}
	return out, nil
}

// at 越界时返回空串：表单里两列长度可能对不上（有一行被浏览器剔掉时）
func at(list []string, i int) string {
	if i < 0 || i >= len(list) {
		return ""
	}
	return list[i]
}

func (s *VpnController) renderServices(errMsg string, saved bool) {
	saved_ := vpn.GetServices().List()
	running := vpn.Relay().Running()
	entries := make([]serviceEntry, 0, len(saved_)+len(vpn.Protocols()))
	seen := make(map[string]bool, len(saved_))
	for _, svc := range saved_ {
		seen[svc.Protocol] = true
		entries = append(entries, serviceEntry{
			row: s.serviceRow(svc, svc.Enabled && running[svc.Protocol]),
			svc: svc,
		})
	}
	// 协议表里的其它协议也列出来。默认给直连：nps 与守护进程同机是绝大多数部署，
	// 也是唯一能让 PPTP / IKEv2 跑起来的拓扑，不该让用户先去理解「中继」再改回来。
	for _, p := range vpn.Protocols() {
		if seen[p.Name] {
			continue
		}
		svc := vpn.RelayService{
			Protocol: p.Name,
			Mode:     vpn.ModeDirect,
			Ports:    vpn.DirectPorts(p),
		}
		entries = append(entries, serviceEntry{row: s.serviceRow(svc, false), svc: svc})
	}
	probeEntries(entries)

	rows := make([]vpnServiceRow, len(entries))
	for i := range entries {
		rows[i] = entries[i].row
	}
	s.Data["services"] = rows
	s.Data["err"] = errMsg
	s.Data["saved"] = saved
	s.display("vpn/services")
}

// probeEntries 并发探测所有已启用的入口。
//
// 探测要真的去拨号：目标在另一台机器且不可达时会等满 probeTimeout，
// 六个入口串行探下来页面能卡住好几秒。各条探测彼此独立、不共享可变状态，
// 所以直接开 goroutine，等全部回来再渲染。
func probeEntries(entries []serviceEntry) {
	var wg sync.WaitGroup
	for i := range entries {
		if !entries[i].row.Enabled {
			// 没启用的协议没必要每次渲染都去拨号
			continue
		}
		wg.Add(1)
		go func(e *serviceEntry) {
			defer wg.Done()
			p, _ := vpn.Lookup(e.svc.Protocol)
			applyProbe(&e.row, vpn.ProbeEntry(p, e.svc))
		}(&entries[i])
	}
	wg.Wait()
}

// serviceRow 把协议能力、端口、运行状态与后端探测合成一行，模板只读这些字段
func (s *VpnController) serviceRow(svc vpn.RelayService, running bool) vpnServiceRow {
	p, _ := vpn.Lookup(svc.Protocol)
	conns, rx, tx := vpn.Relay().Totals(svc.Protocol)
	mode := vpn.NormalizeMode(svc.Mode)
	direct := mode == vpn.ModeDirect
	rows := make([]vpnRelayPortRow, 0, len(svc.Ports))
	for _, port := range svc.Ports {
		target := port.Target
		if direct {
			// 直连没有转发这一步，把 target 留着只会让人以为还在中继
			target = ""
		}
		rows = append(rows, vpnRelayPortRow{Port: port.Port, Target: target})
	}
	row := vpnServiceRow{
		Protocol:  svc.Protocol,
		TitleKey:  p.TitleKey,
		Title:     p.Title,
		SceneKey:  p.SceneKey,
		Scene:     p.Scene,
		Backend:   p.Backend,
		PortsText: portsText(p.Ports),
		Ports:     svc.Ports,
		PortRows:  rows,
		CanRelay:  vpn.CanRelay(p),
		CanDirect: vpn.CanDirect(p),
		Mode:      mode,
		Direct:    direct,
		// 每个协议不能走某条路的原因不一样（GRE / 固定端口 / 没有服务端监听），
		// 页面按协议取对应那条说明，不要一句「不支持」打发
		BlockKey:  "info-vpnedge" + svc.Protocol,
		Enabled:   svc.Enabled,
		Running:   running,
		DaemonKey: daemonKeyFor(svc.Protocol),
		Env:       vpn.InspectBackend(svc.Protocol),
		Conns:     conns,
		RxBytes:   rx,
		TxBytes:   tx,
	}
	// 有表单就给拓扑下拉：只有 SSTP 两条路都通，其余协议要么只能直连
	// （GRE / 固定端口走不了中继），要么根本没有服务端监听。把两个选项都摆出来、
	// 再就地说明另一条为什么走不通，比直接藏掉那个选项更让人明白。
	if row.Env.Block != "" {
		row.EnvKey = "info-vpnenv" + row.Env.Block
	}
	if task, ok := vpn.LastDeploy(svc.Protocol); ok {
		row.Deploy = &task
	}
	row.HasMode = row.CanRelay || row.CanDirect
	if row.HasMode && !row.CanRelay {
		row.RelayWarnKey = row.BlockKey
	}
	// 探测挪到 probeEntries 并发跑了，这里只负责把这一行拼出来
	return row
}

// daemonKeyFor 返回该协议守护进程的提示词条 id。
// 没有外部守护进程的协议（SOCKS5 是 nps 自己内置的）返回空，页面就不显示这一行。
func daemonKeyFor(protocol string) string {
	switch protocol {
	case "pptp", "l2tp", "sstp":
		return "info-vpndaemon-accel"
	case "ikev2", "ipsec":
		return "info-vpndaemon-strongswan"
	}
	return ""
}

// applyProbe 把多端口探测的结果压成一行展示。
// 只要有一条不通就算不通——IKEv2 只开了 500 没开 4500 时，客户端同样是连不上。
// 结论文字由页面按 ProbeCode 取词条渲染（英文界面不能冒出中文），这里只给地址。
func applyProbe(row *vpnServiceRow, probes []vpn.ProbeResult) {
	if len(probes) == 0 {
		return
	}
	ok := true
	code := ""
	cmd := ""
	addrs := make([]string, 0, len(probes))
	for _, p := range probes {
		addrs = append(addrs, p.Target)
		if !p.OK {
			ok = false
			// 端口对不上比「拒绝连接」更具体，优先展示它
			if code == "" || p.Code == vpn.ProbePortMismatch {
				code = p.Code
				// 命令跟着结论走：多端口里哪条不通，就给那条的查占用命令
				cmd = p.Cmd
			}
			continue
		}
		if p.Code != vpn.ProbeOK && code == "" {
			// UDP 判为「已绑定」时保留它自己的码：这句话必须带上
			// 「看不出是哪个进程」的限定，压成通用 ok 会让 500 上系统自带的
			// IKE 服务看起来像是我们的守护进程
			code = p.Code
			cmd = p.Cmd
		}
	}
	row.ProbeOK = ok
	if code == "" {
		code = vpn.ProbeOK
	}
	row.ProbeCode = code
	row.ProbeCmd = cmd
	row.ProbeAddr = strings.Join(addrs, ", ")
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

// Plan 生成部署计划：GET 出表单，POST 出隧道清单与配置文件。
// do=create 时顺带把清单里的隧道建出来——计划本身只是文本，
// 让用户照着抄一遍、再自己填客户端 ID，正是这一步最容易卡住的地方。
func (s *VpnController) Plan() {
	if !s.vpnGuard("plan") {
		return
	}
	form, reportKey, reportSource := s.planForm()
	protocol := form.Protocol
	clients := clientSelectOptions(s.Ctx.Input.Query("client_id"), 0)
	clientId := selectedClientId(clients)
	s.Data["form"] = form
	s.Data["protocols"] = protocolViews(protocol)
	s.Data["store_users"] = len(vpn.GetStore().Users(protocol))
	s.Data["report_source"] = reportSource
	s.Data["api_key_set"] = beego.AppConfig.String("api_key") != ""
	s.Data["clients"] = clients
	s.Data["selected_client"] = clientId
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
		Mode:       form.Mode,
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
		tunnels = append(tunnels, vpnTunnelView{TunnelSpec: t, AddURL: tunnelAddURL(base, t, clientId)})
	}
	s.Data["plan"] = plan
	s.Data["plan_capable"] = plan.Transport == vpn.TransportTunnel
	s.Data["tunnels"] = tunnels
	s.Data["plan_files"] = planFiles(plan.Files)

	if s.GetString("do") == "create" {
		view := vpnCreateView{}
		switch {
		case form.Direct:
			// 直连时公网端口归守护进程，再建一条隧道只会两边抢同一个端口
			view.Err = "直连模式下没有隧道可建：公网端口由守护进程自己占用，再建隧道会和它抢端口"
		case plan.Transport != vpn.TransportTunnel:
			view.Err = "该协议的数据面是 GRE / 原生 ESP，隧道载不动它：把守护进程装在这台服务器上（直连模式）即可"
		default:
			view.Results, view.Err = s.createTunnels(plan.Tunnels, clientId)
			for _, r := range view.Results {
				switch r.State {
				case "created":
					view.Created++
				case "exists":
					view.Exists++
				default:
					view.Failed++
				}
			}
		}
		s.Data["create"] = view
	}
	s.display()
}

// planForm 解析部署表单：GET 给默认值，POST 按提交内容回填。
// 抽出来是因为 Plan 里既要回填页面，又要拿这些值去算计划，两处必须用同一份结果。
func (s *VpnController) planForm() (vpnPlanForm, string, string) {
	form := vpnPlanForm{
		Protocol:  defaultVpnProtocol,
		Mode:      vpn.ModeDirect,
		Pool:      vpn.DefaultPool,
		DNS:       vpn.DefaultDNS,
		ReportURL: s.defaultReportURL(),
	}
	reportKey, reportSource := "", ""
	if s.Ctx.Request.Method == http.MethodPost {
		form = vpnPlanForm{
			Protocol:   strings.ToLower(strings.TrimSpace(s.GetString("protocol"))),
			Mode:       vpn.NormalizeMode(s.GetString("mode")),
			PublicHost: strings.TrimSpace(s.GetString("public_host")),
			Target:     strings.TrimSpace(s.GetString("target")),
			Pool:       strings.TrimSpace(s.GetString("pool")),
			DNS:        strings.TrimSpace(s.GetString("dns")),
			CertCN:     strings.TrimSpace(s.GetString("cert_cn")),
			ReportURL:  strings.TrimSpace(s.GetString("report_url")),
		}
		if form.Protocol == "" {
			form.Protocol = defaultVpnProtocol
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
	form.Mode = vpn.NormalizeMode(form.Mode)
	form.Direct = form.Mode == vpn.ModeDirect
	return form, reportKey, reportSource
}

// createTunnels 把计划清单里的隧道真正建出来。
// 重复点击不报错：同类型同端口的隧道已存在就跳过，否则第二次点会得到「端口已被占用」。
func (s *VpnController) createTunnels(specs []vpn.TunnelSpec, clientId int) ([]vpnTunnelResult, string) {
	client, err := file.GetDb().GetClient(clientId)
	if err != nil {
		return nil, "还没有选择客户端：隧道的流量最后要由某个 npc 转到内网，先在「客户端」页加一个，或让 npc 用它自己的 vkey 连上来"
	}
	results := make([]vpnTunnelResult, 0, len(specs))
	for _, spec := range specs {
		row := vpnTunnelResult{Mode: spec.Mode, Port: spec.Port}
		if existing := findTunnel(spec.Mode, spec.Port); existing != nil {
			row.State, row.Detail = "exists", strconv.Itoa(existing.Id)
			results = append(results, row)
			continue
		}
		if !tool.TestServerPort(spec.Port, spec.Mode) {
			row.State, row.Detail = "failed", "端口已被占用，或不在 allow_ports 白名单内"
			results = append(results, row)
			continue
		}
		t := &file.Tunnel{
			Id:     int(file.GetDb().JsonDb.GetTaskId()),
			Port:   spec.Port,
			Mode:   spec.Mode,
			Target: &file.Target{TargetStr: spec.Target},
			Remark: spec.Remark,
			Status: true,
			Client: client,
			Flow:   &file.Flow{},
		}
		if err := file.GetDb().NewTask(t); err != nil {
			row.State, row.Detail = "failed", err.Error()
			results = append(results, row)
			continue
		}
		if err := server.AddTask(t); err != nil {
			// 起不来就把刚写进 tasks.json 的那条删掉，否则残留一条永远不生效的隧道
			_ = file.GetDb().DelTask(t.Id)
			row.State, row.Detail = "failed", err.Error()
			results = append(results, row)
			continue
		}
		row.State, row.Detail = "created", strconv.Itoa(t.Id)
		results = append(results, row)
	}
	return results, ""
}

// findTunnel 按类型 + 端口找已存在的隧道，供一键创建做幂等判断
func findTunnel(mode string, port int) *file.Tunnel {
	var found *file.Tunnel
	file.GetDb().JsonDb.Tasks.Range(func(key, value interface{}) bool {
		t := value.(*file.Tunnel)
		if t.Mode == mode && t.Port == port {
			found = t
			return false
		}
		return true
	})
	return found
}

// clientSelectOptions 给出「目标客户端」下拉项，供部署页与新建隧道页共用。
// preset 是链接里带的 ID，空或找不到时选中第一个：否则用户没选就提交，
// 只会换回一句「未找到客户端」（客户端 ID 不是 1..N 连续，事后很难猜对）。
// onlyClient 大于 0 时只列这一个（子账号登录时用，避免看到别人的客户端清单）。
func clientSelectOptions(preset string, onlyClient int) []vpnClientOption {
	var opts []vpnClientOption
	file.GetDb().JsonDb.Clients.Range(func(key, value interface{}) bool {
		c := value.(*file.Client)
		if c.NoDisplay {
			return true
		}
		if onlyClient > 0 && c.Id != onlyClient {
			return true
		}
		label := strings.TrimSpace(c.Remark)
		if label == "" {
			label = "npc"
		}
		opts = append(opts, vpnClientOption{Id: c.Id, Label: label})
		return true
	})
	sort.Slice(opts, func(i, j int) bool { return opts[i].Id < opts[j].Id })
	presetId, _ := strconv.Atoi(strings.TrimSpace(preset))
	hit := -1
	for i, o := range opts {
		if o.Id == presetId {
			hit = i
			break
		}
	}
	if hit < 0 && len(opts) > 0 {
		hit = 0
	}
	if hit >= 0 {
		opts[hit].Selected = true
	}
	return opts
}

func selectedClientId(opts []vpnClientOption) int {
	for _, o := range opts {
		if o.Selected {
			return o.Id
		}
	}
	return 0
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

// tunnelAddURL 生成预填好的新建隧道链接，跳过去就是填好 mode/port/target/client_id 的表单。
// client_id 必须带上：add 页的客户端下拉默认选中第一个，但链接里的目标客户端才是用户挑的那个。
func tunnelAddURL(base string, t vpn.TunnelSpec, clientId int) string {
	q := url.Values{}
	q.Set("type", t.Mode)
	q.Set("port", strconv.Itoa(t.Port))
	q.Set("target", t.Target)
	q.Set("remark", t.Remark)
	if clientId > 0 {
		q.Set("client_id", strconv.Itoa(clientId))
	}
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
