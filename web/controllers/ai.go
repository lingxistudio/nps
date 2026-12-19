package controllers

// AI 反向代理后台：一个页面看状态、最近请求和接入方式。
// 代理本身跑在独立端口（server/aiproxy），这里只读它暴露的状态，
// 因此页面停掉不影响正在用 AI 入口的客户端。

import (
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"ehang.io/nps/server/aiproxy"
	"github.com/astaxie/beego"
)

type AiController struct {
	BaseController
}

// aiRequestRow 是最近请求表的一行，时间与耗时在这里就格式化成字符串，
// 免得模板里再做一次运算。
type aiRequestRow struct {
	Id         int64  `json:"id"`
	Time       string `json:"time"`
	Client     string `json:"client"`
	Endpoint   string `json:"endpoint"`
	Model      string `json:"model"`
	Stream     bool   `json:"stream"`
	Status     int    `json:"status"`
	Ok         bool   `json:"ok"`
	Duration   string `json:"duration"`
	Prompt     int    `json:"prompt_tokens"`
	Completion int    `json:"completion_tokens"`
	Err        string `json:"err,omitempty"`
}

// Index 渲染状态页
func (s *AiController) Index() {
	if !s.aiGuard() {
		return
	}
	p := aiproxy.Current()
	s.Data["ai_enabled"] = p != nil
	s.Data["ai_port"] = strings.TrimSpace(beego.AppConfig.DefaultString("ai_proxy_port", ""))
	s.Data["ai_upstream"] = strings.TrimSpace(beego.AppConfig.DefaultString("ai_proxy_upstream", "https://generativelanguage.googleapis.com"))
	s.Data["ai_default_model"] = strings.TrimSpace(beego.AppConfig.DefaultString("ai_proxy_model", "gemini-2.5-flash"))
	s.Data["ai_allow_ip"] = strings.TrimSpace(beego.AppConfig.DefaultString("ai_proxy_allow_ip", ""))
	s.Data["ai_has_key"] = strings.TrimSpace(beego.AppConfig.DefaultString("ai_proxy_key", "")) != ""
	s.Data["ai_has_token"] = strings.TrimSpace(beego.AppConfig.DefaultString("ai_proxy_token", "")) != ""

	snap := aiproxy.Snapshot{}
	if p != nil {
		snap = p.Stats().Snapshot()
		s.Data["ai_upstream"] = p.Upstream()
		s.Data["ai_default_model"] = p.DefaultModel()
		s.Data["ai_has_key"] = p.HasKey()
		s.Data["ai_has_token"] = p.HasToken()
		s.Data["ai_models_error"] = p.ModelsError()
	}
	// 页面上的两个勾选框分别表示「已设上游 key」「已设客户端令牌」，
	// 与顶部的 ai_has_key / ai_has_token 同源，单独给模板一套语义清楚的变量
	s.Data["ai_key_set"] = s.Data["ai_has_key"]
	s.Data["ai_token_set"] = s.Data["ai_has_token"]
	base, native := s.aiURLs(p)
	s.Data["ai_base_url"] = base
	s.Data["ai_native_url"] = native
	s.fillAiStats(snap)
	s.fillAntigravity()
	s.fillAiKeys()
	s.Data["requests"] = aiRows(snap.Recent)
	s.Data["ai_uptime"] = humanUptime(snap.Uptime)
	s.display()
}

// fillAntigravity 把账号列表与开关状态交给页面
func (s *AiController) fillAntigravity() {
	ag := aiproxy.GetAntigravity()
	s.Data["ai_ag_on"] = ag != nil
	if ag == nil {
		return
	}
	st := ag.Status()
	s.Data["ai_ag_accounts"] = ag.Accounts()
	s.Data["ai_ag_model_count"] = st.Models
	s.Data["ai_ag_ready"] = st.Ready
	s.Data["ai_ag_usable"] = st.Usable
	s.Data["ai_ag_blocked"] = st.Blocked
	s.Data["ai_ag_models_error"] = st.ModelsError
	s.Data["ai_ag_models"] = ag.Models()
}

// fillAiKeys 把下游 API Key 列表交给页面
func (s *AiController) fillAiKeys() {
	km := aiproxy.GetKeyManager()
	s.Data["ai_key_store"] = km != nil
	if km == nil {
		return
	}
	s.Data["ai_keys"] = km.List()
	s.Data["ai_key_count"] = km.Count()
	// 只要 key 表里有条目（哪怕全停用）或配了共享令牌，访问就要求凭据
	s.Data["ai_key_auth_on"] = km.Count() > 0 || currentAiToken() != ""
}

// KeyAdd 新增一个下游 API Key。完整 key 只在这次响应里返回，
// 之后页面只能看到头尾，避免明文挂在列表上被人顺手复制走。
func (s *AiController) KeyAdd() {
	if !s.agGuardJSON() {
		return
	}
	km := aiproxy.GetKeyManager()
	if km == nil {
		s.agFail("API key store is not ready, restart nps")
		return
	}
	item, secret, err := km.Add(s.GetString("name"), s.GetString("key"))
	if err != nil {
		s.agFail(err.Error())
		return
	}
	s.Data["json"] = map[string]interface{}{"ok": true, "key": secret, "item": item}
	s.ServeJSON()
}

// KeyRemove 删除一个下游 API Key
func (s *AiController) KeyRemove() {
	if !s.agGuardJSON() {
		return
	}
	km := aiproxy.GetKeyManager()
	if km == nil {
		s.agFail("API key store is not ready, restart nps")
		return
	}
	if err := km.Remove(strings.TrimSpace(s.GetString("id"))); err != nil {
		s.agFail(err.Error())
		return
	}
	s.Data["json"] = map[string]interface{}{"ok": true}
	s.ServeJSON()
}

// KeyToggle 启用或停用一个下游 API Key，立即生效
func (s *AiController) KeyToggle() {
	if !s.agGuardJSON() {
		return
	}
	km := aiproxy.GetKeyManager()
	if km == nil {
		s.agFail("API key store is not ready, restart nps")
		return
	}
	on := s.GetString("enabled") == "1"
	if err := km.SetEnabled(strings.TrimSpace(s.GetString("id")), on); err != nil {
		s.agFail(err.Error())
		return
	}
	s.Data["json"] = map[string]interface{}{"ok": true, "enabled": on}
	s.ServeJSON()
}

// AgReset 清掉账号的「被上游拒绝」标记。Google 侧验证做完后点一下即可，
// 不必等冷却时间过去也不必重启 nps。
func (s *AiController) AgReset() {
	if !s.agGuardJSON() {
		return
	}
	ag := aiproxy.GetAntigravity()
	if ag == nil {
		s.agFail("Antigravity 未启用")
		return
	}
	s.Data["json"] = map[string]interface{}{"ok": true, "cleared": ag.ResetBlocked()}
	s.ServeJSON()
}

// AgRefreshModels 立即向 Google 重新拉一次模型清单。
// 登录时拉取失败（网络抖动或上游改版）之后靠它补回来。
func (s *AiController) AgRefreshModels() {
	if !s.agGuardJSON() {
		return
	}
	ag := aiproxy.GetAntigravity()
	if ag == nil {
		s.agFail("Antigravity 未启用：在 nps.conf 里加一行 ai_proxy_antigravity=on 后重启 nps")
		return
	}
	list, err := ag.RefreshModels()
	if err != nil {
		s.agFail(err.Error())
		return
	}
	s.Data["json"] = map[string]interface{}{"ok": true, "models": list, "count": len(list)}
	s.ServeJSON()
}

// SaveAuth 在页面上设置 ai_proxy_key / ai_proxy_token / ai_proxy_allow_ip。
// 写回 nps.conf 并立即对已启动的代理生效，不需要重启 nps。
func (s *AiController) SaveAuth() {
	if !s.agGuardJSON() {
		return
	}
	key := strings.TrimSpace(s.GetString("ai_proxy_key"))
	token := strings.TrimSpace(s.GetString("ai_proxy_token"))
	// 白名单允许逗号分隔，顺手把空白去掉，避免 "127.0.0.1, 10.0.0.0/8" 里的空格带进配置
	allowIP := normalizeAllowIP(s.GetString("ai_proxy_allow_ip"))
	// 输入框留空表示「不改」，勾了清除才写空 —— 否则管理员想改白名单会顺手把 key 清掉
	key = keepOrSet(key, s.GetString("clear_key") == "1", currentAiKey())
	token = keepOrSet(token, s.GetString("clear_token") == "1", currentAiToken())
	if err := validateAiAuthValue("ai_proxy_key", key); err != nil {
		s.agFail(err.Error())
		return
	}
	if err := validateAiAuthValue("ai_proxy_token", token); err != nil {
		s.agFail(err.Error())
		return
	}
	if err := validateAiAuthValue("ai_proxy_allow_ip", allowIP); err != nil {
		s.agFail(err.Error())
		return
	}
	path := confFilePath()
	for _, kv := range [][2]string{
		{"ai_proxy_key", key},
		{"ai_proxy_token", token},
		{"ai_proxy_allow_ip", allowIP},
	} {
		if err := updateConfValue(path, kv[0], kv[1]); err != nil {
			s.agFail(fmt.Sprintf("write %s to %s failed: %s", kv[0], path, err.Error()))
			return
		}
	}
	// 写盘成功后再更新内存配置，两边都生效
	for _, kv := range [][2]string{
		{"ai_proxy_key", key},
		{"ai_proxy_token", token},
		{"ai_proxy_allow_ip", allowIP},
	} {
		if err := beego.AppConfig.Set(kv[0], kv[1]); err != nil {
			s.agFail(err.Error())
			return
		}
	}
	if p := aiproxy.Current(); p != nil {
		p.UpdateAuth(key, token, allowIP)
	}
	s.Data["json"] = map[string]interface{}{
		"ok":        true,
		"applied":   aiproxy.Current() != nil,
		"has_key":   key != "",
		"has_token": token != "",
	}
	s.ServeJSON()
}

// currentAiKey / currentAiToken 取内存里生效的值，用于「留空不改」时保持原样
func currentAiKey() string {
	return strings.TrimSpace(beego.AppConfig.DefaultString("ai_proxy_key", ""))
}

func currentAiToken() string {
	return strings.TrimSpace(beego.AppConfig.DefaultString("ai_proxy_token", ""))
}

// keepOrSet：清除复选框优先；输入框有值就用新值；都没给就保持当前值
func keepOrSet(input string, clear bool, current string) string {
	if clear {
		return ""
	}
	if input != "" {
		return input
	}
	return current
}

// normalizeAllowIP 把 "127.0.0.1, 10.0.0.0/8" 规整成 "127.0.0.1,10.0.0.0/8"
func normalizeAllowIP(raw string) string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if v := strings.TrimSpace(p); v != "" {
			out = append(out, v)
		}
	}
	return strings.Join(out, ",")
}

// validateAiAuthValue 只挡配置注入：换行、等号会破坏 nps.conf 的行结构
func validateAiAuthValue(name, v string) error {
	if v == "" {
		return nil
	}
	if len(v) > 512 {
		return fmt.Errorf("%s is too long (max 512)", name)
	}
	if strings.ContainsAny(v, "\r\n= \t") {
		return fmt.Errorf("%s must not contain spaces, '=' or line breaks", name)
	}
	return nil
}

// AgLoginStart 生成 Google 授权地址，页面拿到后在新窗口打开
func (s *AiController) AgLoginStart() {
	if !s.agGuardJSON() {
		return
	}
	ag := aiproxy.GetAntigravity()
	if ag == nil {
		s.agFail("Antigravity 未启用：在 nps.conf 里加一行 ai_proxy_antigravity=on 后重启 nps")
		return
	}
	info, err := ag.StartLogin(s.Ctx.Request.Host)
	if err != nil {
		s.agFail(err.Error())
		return
	}
	s.Data["json"] = map[string]interface{}{
		"ok":           true,
		"auth_url":     info.AuthURL,
		"redirect_uri": info.RedirectURI,
	}
	s.ServeJSON()
}

// AgLoginComplete 用授权码（或整条回调地址）换 token 并落盘
func (s *AiController) AgLoginComplete() {
	if !s.agGuardJSON() {
		return
	}
	ag := aiproxy.GetAntigravity()
	if ag == nil {
		s.agFail("Antigravity 未启用：在 nps.conf 里加一行 ai_proxy_antigravity=on 后重启 nps")
		return
	}
	acc, err := ag.CompleteLogin(s.GetString("input"))
	if err != nil {
		s.agFail(err.Error())
		return
	}
	s.Data["json"] = map[string]interface{}{
		"ok":      true,
		"email":   acc.Email,
		"project": acc.ProjectId,
		"models":  len(acc.Models),
	}
	s.ServeJSON()
}

// AgLogout 删除一个已登录账号
func (s *AiController) AgLogout() {
	if !s.agGuardJSON() {
		return
	}
	ag := aiproxy.GetAntigravity()
	if ag == nil {
		s.agFail("Antigravity 未启用")
		return
	}
	if err := ag.Remove(strings.TrimSpace(s.GetString("id"))); err != nil {
		s.agFail(err.Error())
		return
	}
	s.Data["json"] = map[string]interface{}{"ok": true}
	s.ServeJSON()
}

// AgStatus 供页面轮询：账号列表、模型清单、进行中的登录会话
func (s *AiController) AgStatus() {
	if !s.agGuardJSON() {
		return
	}
	ag := aiproxy.GetAntigravity()
	out := map[string]interface{}{"ok": true, "enabled": ag != nil}
	if ag != nil {
		out["accounts"] = ag.Accounts()
		out["models"] = ag.Models()
		out["status"] = ag.Status()
		if li := ag.LoginStatus(); li != nil {
			out["login"] = li
		}
	}
	s.Data["json"] = out
	s.ServeJSON()
}

// agGuardJSON 与 aiGuard 一样只放管理员，但失败时回 JSON 而不是渲染错误页
func (s *AiController) agGuardJSON() bool {
	if s.Data["isAdmin"] == true {
		return true
	}
	s.Ctx.Output.SetStatus(http.StatusForbidden)
	s.Data["json"] = map[string]interface{}{"ok": false, "msg": "admin only"}
	s.ServeJSON()
	s.StopRun()
	return false
}

func (s *AiController) agFail(msg string) {
	s.Ctx.Output.SetStatus(http.StatusOK)
	s.Data["json"] = map[string]interface{}{"ok": false, "msg": msg}
	s.ServeJSON()
	s.StopRun()
}

// aiURLs 拼出给客户端用的地址。
// 监听 0.0.0.0 时 listener.Addr() 是 [::]:port，直接显示出来没人能用，
// 这里换成管理员当前访问后台用的主机名，端口仍取真实监听端口。
func (s *AiController) aiURLs(p *aiproxy.Proxy) (string, string) {
	port := ""
	if p != nil {
		if _, v, err := net.SplitHostPort(p.ListenAddr()); err == nil {
			port = v
		}
	}
	if port == "" {
		port = strings.TrimSpace(beego.AppConfig.DefaultString("ai_proxy_port", ""))
		if i := strings.LastIndex(port, ":"); i >= 0 {
			port = port[i+1:]
		}
	}
	host := strings.TrimSpace(s.Ctx.Request.Host)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if host == "" || host == "::" || host == "0.0.0.0" {
		host = "<nps-host>"
	}
	if port == "" {
		// 没配 ai_proxy_port 时留一个占位符，直接写 http://host/v1 会让人以为 80 端口能用
		return "http://" + host + ":<ai_proxy_port>/v1", "http://" + host + ":<ai_proxy_port>/v1beta"
	}
	return "http://" + host + ":" + port + "/v1", "http://" + host + ":" + port + "/v1beta"
}

// Status 供页面轮询，返回统计与最近请求
func (s *AiController) Status() {
	if s.Data["isAdmin"] != true {
		s.Ctx.Output.SetStatus(http.StatusForbidden)
		s.Data["json"] = map[string]interface{}{"ok": false, "msg": "admin only"}
		s.ServeJSON()
		s.StopRun()
		return
	}
	p := aiproxy.Current()
	out := map[string]interface{}{"ok": true, "enabled": p != nil}
	if p != nil {
		snap := p.Stats().Snapshot()
		out["total"] = snap.Total
		out["failed"] = snap.Failed
		out["active"] = snap.Active
		out["prompt_tokens"] = snap.Prompt
		out["completion_tokens"] = snap.Completion
		out["uptime"] = humanUptime(snap.Uptime)
		out["requests"] = aiRows(snap.Recent)
	}
	s.Data["json"] = out
	s.ServeJSON()
	s.StopRun()
}

// aiGuard 只放管理员进来：页面里含上游 key 是否配置、来源 IP 等部署信息
func (s *AiController) aiGuard() bool {
	s.Data["menu"] = "ai"
	s.SetInfo("ai")
	if s.Data["isAdmin"] != true {
		s.error()
		return false
	}
	return true
}

func (s *AiController) fillAiStats(snap aiproxy.Snapshot) {
	s.Data["ai_total"] = snap.Total
	s.Data["ai_failed"] = snap.Failed
	s.Data["ai_active"] = snap.Active
	s.Data["ai_prompt_tokens"] = snap.Prompt
	s.Data["ai_completion_tokens"] = snap.Completion
}

// aiRows 把记录转成模板 / JSON 共用的行结构，新的在前
func aiRows(records []aiproxy.Record) []aiRequestRow {
	out := make([]aiRequestRow, 0, len(records))
	for _, r := range records {
		out = append(out, aiRequestRow{
			Id:         r.Id,
			Time:       r.Time.Format("15:04:05"),
			Client:     r.Client,
			Endpoint:   r.Endpoint,
			Model:      r.Model,
			Stream:     r.Stream,
			Status:     r.Status,
			Ok:         r.Status >= 200 && r.Status < 400 && r.Err == "",
			Duration:   strconv.FormatInt(r.Duration.Milliseconds(), 10) + "ms",
			Prompt:     r.Prompt,
			Completion: r.Completion,
			Err:        r.Err,
		})
	}
	return out
}

// humanUptime 把运行时长写成 1d2h / 3h4m / 5m6s
func humanUptime(d time.Duration) string {
	if d <= 0 {
		return "-"
	}
	days := int(d.Hours()) / 24
	hours := int(d.Hours()) % 24
	minutes := int(d.Minutes()) % 60
	switch {
	case days > 0:
		return fmt.Sprintf("%dd%dh", days, hours)
	case hours > 0:
		return fmt.Sprintf("%dh%dm", hours, minutes)
	}
	return fmt.Sprintf("%dm%ds", minutes, int(d.Seconds())%60)
}
