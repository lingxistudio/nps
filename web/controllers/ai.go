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
	base, native := s.aiURLs(p)
	s.Data["ai_base_url"] = base
	s.Data["ai_native_url"] = native
	s.fillAiStats(snap)
	s.Data["requests"] = aiRows(snap.Recent)
	s.Data["ai_uptime"] = humanUptime(snap.Uptime)
	s.display()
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
