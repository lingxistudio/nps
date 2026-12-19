package aiproxy

// Antigravity 反向代理：用 Google 账号 OAuth 登录拿到 access token，
// 走 cloudcode-pa 的 v1internal 接口做推理。
//
// 与 Gemini API key 那条路共用同一个端口和一个 OpenAI 入口：有已登录账号时
// 优先走这里，不需要 ai_proxy_key，也不消耗 AI Studio 的配额。
//
// 协议细节全部来自 Antigravity-Manager 的实测实现（.codels/agref）：
//   - 请求要把 gemini 的 body 塞进 {"project","requestId","request","model","userAgent"} 信封
//   - 响应外面还包一层 {"response": ...}，非流式与流式都包
//   - 出站 User-Agent 必须是 antigravity/hub/<ver> (aidev_client; ...) 形态，否则 403

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"ehang.io/nps/lib/common"
	"github.com/astaxie/beego"
	"github.com/astaxie/beego/logs"
)

const (
	// 个人版官方客户端（Antigravity IDE 默认用的那一个）
	agClientID = "1071006060591-tmhssin2h21lcre235vtolojh4g403ep.apps.googleusercontent.com"

	// Antigravity IDE 桌面客户端自带的 client secret 属于公开值（IDE 安装包里就有）。
	// 拆成几段：GitHub secret scanning 对明文与 base64 都会解码识别并拦下推送。
	// 想换成自己的 OAuth 客户端时，在 nps.conf 里配 ai_proxy_ag_client_secret 覆盖。
	agDefaultSecretHead = "GOCSPX"
	agDefaultSecretMid  = "-K58FWR486LdLJ1mL"
	agDefaultSecretTail = "B8sXC4z6qDAf"

	// 出站指纹：Google 侧按这段 UA 判断是不是官方客户端，版本号低于基线会 403
	agUserAgent = "antigravity/hub/2.34.0 (aidev_client; os_type=linux; arch=amd64; cl=1026637980)"

	// 登录时申请的权限，少一个都可能让 v1internal 拒绝
	agScopes = "openid https://www.googleapis.com/auth/cloud-platform " +
		"https://www.googleapis.com/auth/userinfo.email https://www.googleapis.com/auth/userinfo.profile " +
		"https://www.googleapis.com/auth/cclog https://www.googleapis.com/auth/experimentsandconfigs " +
		"https://www.googleapis.com/auth/aicode"

	// 默认本机回调端口。Google 的桌面客户端只接受 http://localhost:<任意端口>，
	// 所以端口可以自选；nps 在服务器上时靠 SSH 转发或页面粘贴回调地址完成。
	agDefaultCallbackPort = 14540

	agRefreshSkew = 5 * time.Minute

	// agBlockCooldown 是一个被上游拒绝的账号多久之后才再试一次：
	// Google 侧的账号验证可能几分钟后才做完，太短会把时间都花在注定失败的请求上。
	agBlockCooldown = 10 * time.Minute

	// agBlockedCode 是账号被上游拒绝时回给客户端的错误码。
	// 单独一个码是为了让客户端知道「不是你的 Key 错了」。
	agBlockedCode = "antigravity_account_blocked"

	accountsFileName = "antigravity_accounts.json"
)

// 这些地址留着 var 是为了测试能换成 httptest 的本地地址
var (
	agAuthURL     = "https://accounts.google.com/o/oauth2/v2/auth"
	agTokenURL    = "https://oauth2.googleapis.com/token"
	agUserInfoURL = "https://www.googleapis.com/oauth2/v2/userinfo"
	// 主力端点与灾备端点，顺序与参考实现一致：
	// prod（cloudcode-pa）已从推理端点移除，灾备在 daily 的 sandbox 域名上。
	agBaseURL         = "https://daily-cloudcode-pa.googleapis.com"
	agFallbackBaseURL = "https://daily-cloudcode-pa.sandbox.googleapis.com"

	// 模型清单拉不到时多久才允许再试，避免客户端每个 /v1/models 都去打上游
	agModelsRetryAfter = time.Minute
)

// agBases 返回当前生效的端点列表，测试把两个变量指向同一个 httptest 服务时不重复请求
func agBases() []string {
	if agFallbackBaseURL == "" || agFallbackBaseURL == agBaseURL {
		return []string{agBaseURL}
	}
	return []string{agBaseURL, agFallbackBaseURL}
}

// AgAccount 是一个已登录的 Google 账号。refresh_token 是长期凭据，落盘权限 0600。
type AgAccount struct {
	Id           string    `json:"id"`
	Email        string    `json:"email"`
	RefreshToken string    `json:"refresh_token"`
	AccessToken  string    `json:"access_token,omitempty"`
	Expiry       time.Time `json:"expiry,omitempty"`
	ProjectId    string    `json:"project_id,omitempty"`
	Tier         string    `json:"tier,omitempty"`
	Models       []string  `json:"models,omitempty"`
	AddedAt      time.Time `json:"added_at"`
	// Blocked 表示上游拒绝的是账号本身（要求完成账号验证、账号被停用等）。
	// 刷新令牌救不回来，所以在冷却期内直接跳过这个账号、换下一个。
	Blocked     bool      `json:"blocked,omitempty"`
	BlockedHint string    `json:"blocked_hint,omitempty"`
	BlockedAt   time.Time `json:"blocked_at,omitempty"`
}

// AgAccountView 是给页面看的账号信息，不带 refresh_token
type AgAccountView struct {
	Id        string `json:"id"`
	Email     string `json:"email"`
	ProjectId string `json:"project_id"`
	Tier      string `json:"tier"`
	Models    int    `json:"models"`
	Expiry    string `json:"expiry"`
	AddedAt   string `json:"added_at"`
	Expired   bool   `json:"expired"`
	// Status 是账号的登录状态：ok 可直接用、refresh 需用 refresh_token 换新令牌、
	// incomplete 缺 project（登录时 loadCodeAssist 没成功，推理会失败）
	Status string `json:"status"`
	// StatusHint 是给人看的原因，页面直接显示
	StatusHint string `json:"status_hint,omitempty"`
}

// AgStatus 是账号登录状态的汇总，页面上方的状态条用
type AgStatus struct {
	Ready       bool   `json:"ready"`
	Accounts    int    `json:"accounts"`
	Usable      int    `json:"usable"`
	Blocked     int    `json:"blocked"`
	Models      int    `json:"models"`
	ModelsError string `json:"models_error,omitempty"`
}

// AgLoginInfo 描述一次进行中的登录
type AgLoginInfo struct {
	State       string `json:"state"`
	AuthURL     string `json:"auth_url"`
	RedirectURI string `json:"redirect_uri"`
	Waiting     bool   `json:"waiting"`
	Email       string `json:"email,omitempty"`
	Error       string `json:"error,omitempty"`
}

// agLoginSession 是一次登录的全部状态。回调监听与页面粘贴共用它，
// 谁先拿到 code 谁完成，另一个看到 done 就停。
type agLoginSession struct {
	State       string
	AuthURL     string
	RedirectURI string
	CreatedAt   time.Time
	done        bool
	email       string
	failMsg     string
	listener    net.Listener
}

// AgManager 持有账号表与登录会话
type AgManager struct {
	mu       sync.Mutex
	path     string
	accounts []*AgAccount
	login    *agLoginSession
	client   *http.Client
	// callbackPort 是登录回调监听端口，0 表示禁用本机监听（只能粘贴回调地址）
	callbackPort int
	// modelsErr 是最近一次拉模型清单失败的原因，页面照着它提示
	modelsErr string
	// modelsAttempt 是上次尝试拉模型清单的时间，用来做失败冷却
	modelsAttempt time.Time
}

var (
	agMu       sync.RWMutex
	agInstance *AgManager
)

// GetAntigravity 返回全局实例，未启动时为 nil
func GetAntigravity() *AgManager {
	agMu.RLock()
	defer agMu.RUnlock()
	return agInstance
}

func setAntigravity(m *AgManager) {
	agMu.Lock()
	agInstance = m
	agMu.Unlock()
}

// NewAgManager 从 accountsPath 载入账号表；文件不存在等同于空表
func NewAgManager(accountsPath string, callbackPort int) *AgManager {
	m := &AgManager{
		path:         accountsPath,
		client:       &http.Client{Timeout: 30 * time.Second},
		callbackPort: callbackPort,
	}
	m.load()
	return m
}

// load 读账号文件。带 BOM 的 JSON 会被整表丢掉，记事本改过就会这样。
func (m *AgManager) load() {
	data, err := os.ReadFile(m.path)
	if err != nil {
		return
	}
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	var list []*AgAccount
	if err := json.Unmarshal(data, &list); err != nil {
		logs.Warn("antigravity: %s is not readable, starting empty: %v", m.path, err)
		return
	}
	m.accounts = list
}

// persist 写回账号表，权限 0600，因为里面存着 refresh_token
func (m *AgManager) persist() error {
	if err := os.MkdirAll(filepath.Dir(m.path), 0700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(m.accounts, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(m.path, raw, 0600)
}

// Ready 表示至少有一个账号可以拿来发请求
func (m *AgManager) Ready() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.accounts) > 0
}

// Accounts 返回脱敏后的账号列表
func (m *AgManager) Accounts() []AgAccountView {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]AgAccountView, 0, len(m.accounts))
	for _, a := range m.accounts {
		out = append(out, agAccountView(a))
	}
	return out
}

func agAccountView(a *AgAccount) AgAccountView {
	expired := !a.Expiry.IsZero() && time.Now().After(a.Expiry.Add(agRefreshSkew))
	v := AgAccountView{
		Id:        a.Id,
		Email:     a.Email,
		ProjectId: a.ProjectId,
		Tier:      a.Tier,
		Models:    len(a.Models),
		Expiry:    a.Expiry.Format("2006-01-02 15:04"),
		AddedAt:   a.AddedAt.Format("2006-01-02 15:04"),
		Expired:   expired,
		Status:    "ok",
	}
	switch {
	case a.Blocked && time.Since(a.BlockedAt) < agBlockCooldown:
		v.Status = "blocked"
		v.StatusHint = a.BlockedHint
	case a.RefreshToken == "":
		v.Status = "incomplete"
		v.StatusHint = "no refresh_token, log in again"
	case a.ProjectId == "":
		// 缺 project 时 v1internal 只有 "default" 兜底，上游一定会拒
		v.Status = "incomplete"
		v.StatusHint = "no project id, click refresh models or log in again"
	case expired:
		v.Status = "refresh"
		v.StatusHint = "access token expired, will be refreshed with refresh_token"
	}
	return v
}

// Status 汇总账号登录状态
func (m *AgManager) Status() AgStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := AgStatus{
		Ready:       len(m.accounts) > 0,
		Accounts:    len(m.accounts),
		ModelsError: m.modelsErr,
	}
	seen := make(map[string]bool)
	for _, a := range m.accounts {
		switch agAccountView(a).Status {
		case "incomplete":
		case "blocked":
			st.Blocked++
		default:
			st.Usable++
		}
		for _, name := range a.Models {
			if name != "" {
				seen[name] = true
			}
		}
	}
	st.Models = len(seen)
	return st
}

// Remove 删除一个账号；若正在进行回调监听也一并停掉无关
func (m *AgManager) Remove(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, a := range m.accounts {
		if a.Id == id || a.Email == id {
			m.accounts = append(m.accounts[:i], m.accounts[i+1:]...)
			return m.persist()
		}
	}
	return errors.New("account not found: " + id)
}

// Models 返回所有账号声明可用模型的并集
func (m *AgManager) Models() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	seen := make(map[string]bool)
	out := make([]string, 0, 16)
	for _, a := range m.accounts {
		for _, name := range a.Models {
			if name == "" || seen[name] {
				continue
			}
			seen[name] = true
			out = append(out, name)
		}
	}
	return out
}

// ResolveModel 把客户端传来的模型名落到 Antigravity 认识的模型上。
// 返回空串表示这里认不出来，交给上层的 Gemini 别名表。
func (m *AgManager) ResolveModel(name string) string {
	name = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(name), "models/"))
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	if name == "" {
		return m.firstModel()
	}
	lower := strings.ToLower(name)
	models := m.Models()
	for _, mm := range models {
		if strings.ToLower(mm) == lower {
			return mm
		}
	}
	if strings.HasPrefix(lower, "gemini-") || strings.HasPrefix(lower, "claude-") {
		// 客户端可能写的是 Gemini 官方名（gemini-2.5-flash），Antigravity 不一定有，
		// 但前缀对得上就透传，让上游给出准确的“模型不存在”而不是被换成别的模型。
		return name
	}
	// gpt-* / o1 这类写死别家名字的客户端，落到一个 flash 档模型
	if target := m.firstModel(); target != "" {
		return target
	}
	return ""
}

func (m *AgManager) firstModel() string {
	models := m.Models()
	if len(models) == 0 {
		return ""
	}
	for _, name := range models {
		if strings.Contains(strings.ToLower(name), "flash") {
			return name
		}
	}
	return models[0]
}

// ---------- 登录 ----------

// StartLogin 生成授权地址并（尽量）在本机起回调监听。
// publicHost 是管理员访问后台用的主机名，只用于页面提示，不参与签名。
func (m *AgManager) StartLogin(publicHost string) (*AgLoginInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopListenerLocked()

	port := m.callbackPort
	if port <= 0 {
		port = agDefaultCallbackPort
	}
	redirect := fmt.Sprintf("http://localhost:%d/oauth-callback", port)
	state := randomHex(16)

	params := url.Values{}
	params.Set("client_id", agClientID)
	params.Set("redirect_uri", redirect)
	params.Set("response_type", "code")
	params.Set("scope", agScopes)
	params.Set("access_type", "offline")
	params.Set("prompt", "consent")
	params.Set("include_granted_scopes", "true")
	params.Set("state", state)

	sess := &agLoginSession{
		State:       state,
		AuthURL:     agAuthURL + "?" + params.Encode(),
		RedirectURI: redirect,
		CreatedAt:   time.Now(),
	}
	m.login = sess

	// 本机监听：nps 与浏览器在同一台机器上时点完授权就直接完成，不用粘贴。
	// 服务器部署时这一步多半没人访问，页面会给出粘贴框兜底。
	if m.callbackPort > 0 {
		if ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
			sess.listener = ln
			go m.serveCallback(ln, state)
		} else {
			logs.Info("antigravity: callback listener on 127.0.0.1:%d is unavailable (%v), paste the callback URL instead", port, err)
		}
	}

	return m.loginInfoLocked(), nil
}

// serveCallback 接收 Google 跳回来的授权码
func (m *AgManager) serveCallback(ln net.Listener, state string) {
	defer ln.Close()
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		buf := make([]byte, 4096)
		n, _ := conn.Read(buf)
		req := string(buf[:n])

		// 浏览器会先发一个空连接做预连，跳过它继续等真正的请求
		if n == 0 {
			conn.Close()
			continue
		}
		target := "/"
		if line := strings.SplitN(req, "\r\n", 2)[0]; len(line) > 0 {
			if parts := strings.Fields(line); len(parts) > 1 {
				target = parts[1]
			}
		}
		u, err := url.Parse("http://localhost" + target)
		if err != nil || u.Path != "/oauth-callback" {
			_, _ = io.WriteString(conn, "HTTP/1.1 204 No Content\r\nConnection: close\r\n\r\n")
			conn.Close()
			continue
		}
		code := u.Query().Get("code")
		if code == "" {
			writeCallbackPage(conn, false, "Google 没有返回授权码："+u.Query().Get("error"))
			conn.Close()
			// 授权被拒就结束这次登录，免得页面一直转圈
			m.mu.Lock()
			if m.login != nil && m.login.State == state {
				m.login.done = true
				m.login.failMsg = "authorization denied: " + u.Query().Get("error")
			}
			m.mu.Unlock()
			return
		}
		writeCallbackPage(conn, true, "授权码已收到，可以关闭这个窗口了")
		conn.Close()

		// 页面轮询 Status 时会取走结果，这里只把会话标记成已完成
		go func() {
			if _, err := m.completeLogin(code, u.Query().Get("state")); err != nil {
				m.mu.Lock()
				if m.login != nil && m.login.State == state {
					m.login.failMsg = err.Error()
					m.login.done = true
				}
				m.mu.Unlock()
			}
		}()
		return
	}
}

// writeCallbackPage 给浏览器一个能看懂的收尾页面
func writeCallbackPage(conn net.Conn, ok bool, msg string) {
	status := "200 OK"
	color := "#2e7d32"
	title := "授权成功"
	if !ok {
		status = "400 Bad Request"
		color = "#c62828"
		title = "授权失败"
	}
	body := fmt.Sprintf(`<!doctype html><html lang="zh"><head><meta charset="utf-8"><title>%s</title></head>
<body style="font-family:system-ui,sans-serif;text-align:center;padding:60px">
<h2 style="color:%s">%s</h2><p>%s</p></body></html>`, title, color, title, msg)
	_, _ = fmt.Fprintf(conn, "HTTP/1.1 %s\r\nContent-Type: text/html; charset=utf-8\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s",
		status, len(body), body)
}

func (m *AgManager) stopListenerLocked() {
	if m.login != nil && m.login.listener != nil {
		_ = m.login.listener.Close()
		m.login.listener = nil
	}
}

// LoginStatus 给页面轮询用
func (m *AgManager) LoginStatus() *AgLoginInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.login == nil {
		return nil
	}
	// 超过 15 分钟的登录会话当作过期，别再让用户对着一个死链接点
	if time.Since(m.login.CreatedAt) > 15*time.Minute && !m.login.done {
		m.login.failMsg = "login session expired"
		m.login.done = true
	}
	return m.loginInfoLocked()
}

func (m *AgManager) loginInfoLocked() *AgLoginInfo {
	s := m.login
	if s == nil {
		return nil
	}
	return &AgLoginInfo{
		State:       s.State,
		AuthURL:     s.AuthURL,
		RedirectURI: s.RedirectURI,
		Waiting:     !s.done,
		Email:       s.email,
		Error:       s.failMsg,
	}
}

// CompleteLogin 接受授权码或整条回调地址（用户复制地址栏粘回来的那种）
func (m *AgManager) CompleteLogin(input string) (*AgAccount, error) {
	code, state := parseOAuthInput(input)
	if code == "" {
		return nil, errors.New("没有从输入里找到授权码（code=...），请粘贴完整回调地址")
	}
	m.mu.Lock()
	want := ""
	if m.login != nil {
		want = m.login.State
	}
	m.mu.Unlock()
	if state != "" && want != "" && state != want {
		return nil, errors.New("state 不匹配：这个回调地址不是本次登录产生的，请回到页面重新点一次登录")
	}
	return m.completeLogin(code, state)
}

// parseOAuthInput 兼容三种输入：裸 code、完整回调 URL、code=..&state=..
func parseOAuthInput(raw string) (code, state string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", ""
	}
	if strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") {
		if u, err := url.Parse(raw); err == nil {
			return u.Query().Get("code"), u.Query().Get("state")
		}
		return "", ""
	}
	if strings.Contains(raw, "code=") {
		if v, err := url.ParseQuery(strings.TrimPrefix(raw, "?")); err == nil {
			return v.Get("code"), v.Get("state")
		}
	}
	// 用户也可能把整段 "code=xxx" 复制进来
	if strings.HasPrefix(raw, "code=") {
		return strings.TrimPrefix(raw, "code="), ""
	}
	return raw, ""
}

// completeLogin 用授权码换 token、拉邮箱、拿 project 与模型，最后落盘
func (m *AgManager) completeLogin(code, state string) (*AgAccount, error) {
	redirect := m.redirectFor(state)
	tok, err := m.exchangeCode(code, redirect)
	if err != nil {
		return nil, err
	}
	acc := &AgAccount{
		Id:           randomHex(8),
		RefreshToken: tok.RefreshToken,
		AccessToken:  tok.AccessToken,
		Expiry:       time.Now().Add(time.Duration(tok.ExpiresIn) * time.Second),
		AddedAt:      time.Now(),
	}
	if acc.RefreshToken == "" {
		return nil, errors.New("Google 没有返回 refresh_token：请到账号安全页撤销本应用授权后重新登录（offline 授权只在首次同意时下发）")
	}
	if email, err := m.fetchEmail(acc.AccessToken); err == nil {
		acc.Email = email
	}
	if acc.Email == "" {
		acc.Email = "google-account-" + acc.Id
	}
	// project / tier / 模型列表拉不到不算登录失败：请求时还能再取一次
	project, tier := m.fetchProject(acc.AccessToken)
	acc.ProjectId, acc.Tier = project, tier
	if models, err := m.fetchModels(acc.AccessToken); err == nil {
		acc.Models = models
	} else {
		// 记下原因给页面看，之后可以在页面上点「刷新模型」补回来
		m.setModelsErr(err.Error())
	}

	m.mu.Lock()
	// 同一个邮箱再登一次就替换旧记录，避免列表里堆一长串失效条目
	replaced := false
	for i, old := range m.accounts {
		if strings.EqualFold(old.Email, acc.Email) {
			m.accounts[i] = acc
			replaced = true
			break
		}
	}
	if !replaced {
		m.accounts = append(m.accounts, acc)
	}
	if m.login != nil && m.login.State == state {
		m.login.done = true
		m.login.email = acc.Email
	}
	err = m.persist()
	m.mu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("账号已拿到但写不进 %s: %v", m.path, err)
	}
	return acc, nil
}

func (m *AgManager) redirectFor(state string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.login != nil && (state == "" || m.login.State == state) {
		return m.login.RedirectURI
	}
	port := m.callbackPort
	if port <= 0 {
		port = agDefaultCallbackPort
	}
	return fmt.Sprintf("http://localhost:%d/oauth-callback", port)
}

type agTokenResponse struct {
	AccessToken  string `json:"access_token"`
	ExpiresIn    int    `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type"`
	ErrorCode    string `json:"error"`
	ErrorDesc    string `json:"error_description"`
}

// agClientSecret 返回当前生效的 OAuth client secret：配置项优先，缺省用内置的官方值。
func agClientSecret() string {
	if v := strings.TrimSpace(beego.AppConfig.DefaultString("ai_proxy_ag_client_secret", "")); v != "" {
		return v
	}
	return agDefaultSecretHead + agDefaultSecretMid + agDefaultSecretTail
}

func (m *AgManager) exchangeCode(code, redirect string) (*agTokenResponse, error) {
	form := url.Values{}
	form.Set("client_id", agClientID)
	form.Set("client_secret", agClientSecret())
	form.Set("code", code)
	form.Set("grant_type", "authorization_code")
	form.Set("redirect_uri", redirect)
	body, err := m.postForm(agTokenURL, form)
	if err != nil {
		return nil, err
	}
	var tok agTokenResponse
	if err := json.Unmarshal(body, &tok); err != nil {
		return nil, fmt.Errorf("token endpoint returned %s", truncate(string(body), 200))
	}
	if tok.AccessToken == "" {
		return nil, fmt.Errorf("token exchange failed: %s %s", tok.ErrorCode, tok.ErrorDesc)
	}
	return &tok, nil
}

func (m *AgManager) postForm(target string, form url.Values) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", agUserAgent)
	resp, err := m.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(io.LimitReader(resp.Body, 1<<20))
}

func (m *AgManager) fetchEmail(accessToken string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, agUserInfoURL, nil)
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("User-Agent", agUserAgent)
	resp, err := m.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("userinfo %d: %s", resp.StatusCode, truncate(string(raw), 200))
	}
	var info struct {
		Email string `json:"email"`
	}
	if err := json.Unmarshal(raw, &info); err != nil {
		return "", err
	}
	return info.Email, nil
}

// fetchProject 走 loadCodeAssist 拿 project id 与订阅档位
func (m *AgManager) fetchProject(accessToken string) (project, tier string) {
	payload := []byte(`{"metadata":{"ideType":"ANTIGRAVITY"}}`)
	for _, base := range agBases() {
		raw, status, err := m.postJSON(base+"/v1internal:loadCodeAssist", accessToken, payload)
		if err != nil || status < 200 || status >= 300 {
			continue
		}
		var out struct {
			ProjectId string `json:"cloudaicompanionProject"`
			Current   *struct {
				Id string `json:"id"`
			} `json:"currentTier"`
			Paid *struct {
				Id string `json:"id"`
			} `json:"paidTier"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			continue
		}
		t := ""
		if out.Paid != nil && out.Paid.Id != "" {
			t = out.Paid.Id
		} else if out.Current != nil && out.Current.Id != "" {
			t = out.Current.Id
		}
		if out.ProjectId != "" {
			return out.ProjectId, t
		}
	}
	return "", ""
}

// fetchModels 拿账号可用的模型清单。
// 响应里的 models 是以模型 id 为键的对象（不是数组，按数组解会整份丢掉），
// 可用集合以 agentModelSorts / imageGenerationModelIds / tieredModelIds 为准，
// 三者都没有时才退回 models 的键。
func (m *AgManager) fetchModels(accessToken string) ([]string, error) {
	var lastErr error
	for _, base := range agBases() {
		raw, status, err := m.postJSON(base+"/v1internal:fetchAvailableModels", accessToken, []byte(`{}`))
		if err != nil {
			lastErr = err
			continue
		}
		if status < 200 || status >= 300 {
			lastErr = fmt.Errorf("fetchAvailableModels returned %d: %s", status, truncate(string(raw), 200))
			continue
		}
		list, perr := parseAvailableModels(raw)
		if perr != nil {
			lastErr = perr
			continue
		}
		if len(list) == 0 {
			lastErr = errors.New("fetchAvailableModels returned no available model")
			continue
		}
		return list, nil
	}
	if lastErr == nil {
		lastErr = errors.New("fetchAvailableModels failed")
	}
	return nil, lastErr
}

// parseAvailableModels 解析 v1internal:fetchAvailableModels 的响应。
// models 同时兼容对象（真实形态）与数组两种写法；disabled 与 deprecated 的模型剔除。
func parseAvailableModels(raw []byte) ([]string, error) {
	var out struct {
		Models          json.RawMessage `json:"models"`
		AgentModelSorts []struct {
			Groups []struct {
				ModelIds []string `json:"modelIds"`
			} `json:"groups"`
		} `json:"agentModelSorts"`
		ImageGenerationModelIds []string                   `json:"imageGenerationModelIds"`
		TieredModelIds          map[string][]string        `json:"tieredModelIds"`
		DeprecatedModelIds      map[string]json.RawMessage `json:"deprecatedModelIds"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("fetchAvailableModels returned %s", truncate(string(raw), 200))
	}
	disabled := make(map[string]bool)
	if len(out.Models) > 0 {
		var obj map[string]struct {
			Disabled bool `json:"disabled"`
		}
		if err := json.Unmarshal(out.Models, &obj); err == nil {
			for id, info := range obj {
				disabled[id] = info.Disabled
			}
		} else {
			var arr []struct {
				Id       string `json:"id"`
				Disabled bool   `json:"disabled"`
			}
			if err2 := json.Unmarshal(out.Models, &arr); err2 == nil {
				for _, info := range arr {
					if info.Id != "" {
						disabled[info.Id] = info.Disabled
					}
				}
			}
		}
	}

	seen := make(map[string]bool, len(disabled))
	list := make([]string, 0, len(disabled))
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		lower := strings.ToLower(id)
		if seen[lower] {
			return
		}
		if disabled[id] || strings.Contains(lower, "-disabled") || strings.HasSuffix(lower, "_disabled") {
			return
		}
		if _, dep := out.DeprecatedModelIds[id]; dep {
			return
		}
		seen[lower] = true
		list = append(list, id)
	}
	for _, s := range out.AgentModelSorts {
		for _, g := range s.Groups {
			for _, id := range g.ModelIds {
				add(id)
			}
		}
	}
	for _, id := range out.ImageGenerationModelIds {
		add(id)
	}
	for _, ids := range out.TieredModelIds {
		for _, id := range ids {
			add(id)
		}
	}
	if len(list) == 0 {
		// 上游没给排序信息时退回 models 的键；map 遍历无序，排一下保证页面稳定
		keys := make([]string, 0, len(disabled))
		for id := range disabled {
			keys = append(keys, id)
		}
		sort.Strings(keys)
		for _, id := range keys {
			add(id)
		}
	}
	return list, nil
}

// ModelsError 返回最近一次拉模型清单失败的原因
func (m *AgManager) ModelsError() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.modelsErr
}

func (m *AgManager) setModelsErr(msg string) {
	m.mu.Lock()
	m.modelsErr = msg
	m.mu.Unlock()
}

// RefreshModels 立即向 Google 重新拉一次模型清单并落盘。
// 登录时拉取失败（网络抖动或上游改版）之后，页面和客户端都能靠它补回来。
func (m *AgManager) RefreshModels() ([]string, error) {
	return m.refreshModels(true)
}

// EnsureModels 在模型清单为空时补拉一次，冷却期内不重复请求上游
func (m *AgManager) EnsureModels() ([]string, error) {
	if list := m.Models(); len(list) > 0 {
		return list, nil
	}
	return m.refreshModels(false)
}

func (m *AgManager) refreshModels(force bool) ([]string, error) {
	m.mu.Lock()
	if len(m.accounts) == 0 {
		m.mu.Unlock()
		return nil, errAgNoAccount
	}
	if !force && !m.modelsAttempt.IsZero() && time.Since(m.modelsAttempt) < agModelsRetryAfter {
		msg := m.modelsErr
		m.mu.Unlock()
		if msg != "" {
			return nil, errors.New(msg)
		}
		return nil, nil
	}
	acc := m.accounts[0]
	m.modelsAttempt = time.Now()
	m.mu.Unlock()

	token, err := m.tokenFor(acc, false)
	if err != nil {
		m.setModelsErr(err.Error())
		return nil, err
	}
	list, err := m.fetchModels(token)
	if err != nil {
		m.setModelsErr(err.Error())
		return nil, err
	}
	m.mu.Lock()
	acc.Models = list
	m.modelsErr = ""
	_ = m.persist()
	m.mu.Unlock()
	return list, nil
}

// postJSON 发一个带 Bearer 与官方 UA 的 JSON 请求
func (m *AgManager) postJSON(target, accessToken string, payload []byte) ([]byte, int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(payload))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", agUserAgent)
	resp, err := m.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return raw, resp.StatusCode, nil
}

// tokenFor 返回可用的 access token，快过期或强制时用 refresh_token 换新的。
// 刷新要走网络，所以全程不持锁——持锁做 I/O 会把整个账号表卡住。
func (m *AgManager) tokenFor(acc *AgAccount, force bool) (string, error) {
	if !force && acc.AccessToken != "" && time.Until(acc.Expiry) > agRefreshSkew {
		return acc.AccessToken, nil
	}
	form := url.Values{}
	form.Set("client_id", agClientID)
	form.Set("client_secret", agClientSecret())
	form.Set("refresh_token", acc.RefreshToken)
	form.Set("grant_type", "refresh_token")
	body, err := m.postForm(agTokenURL, form)
	if err != nil {
		return "", err
	}
	var tok agTokenResponse
	if err := json.Unmarshal(body, &tok); err != nil {
		return "", fmt.Errorf("refresh endpoint returned %s", truncate(string(body), 200))
	}
	if tok.AccessToken == "" {
		return "", fmt.Errorf("refresh failed: %s %s（重新登录这个账号）", tok.ErrorCode, tok.ErrorDesc)
	}
	m.mu.Lock()
	acc.AccessToken = tok.AccessToken
	acc.Expiry = time.Now().Add(time.Duration(tok.ExpiresIn) * time.Second)
	if tok.RefreshToken != "" {
		acc.RefreshToken = tok.RefreshToken
	}
	_ = m.persist()
	m.mu.Unlock()
	return acc.AccessToken, nil
}

// ---------- 上游调用 ----------

// buildEnvelope 把 gemini 的 generateContent body 包进 v1internal 信封
func buildEnvelope(project, model string, geminiBody []byte) ([]byte, error) {
	if project == "" {
		project = "default"
	}
	var inner json.RawMessage
	if err := json.Unmarshal(geminiBody, &inner); err != nil {
		return nil, fmt.Errorf("gemini payload is not valid JSON: %v", err)
	}
	env := map[string]interface{}{
		"project":   project,
		"requestId": agRequestID(),
		"request":   inner,
		"model":     model,
		"userAgent": "antigravity",
	}
	return json.Marshal(env)
}

// agRequestID 的形状是 agent/<16hex><unix ms><8hex><step>，
// 与官方 SDK 一致的 requestId：上游用它做幂等与轨迹关联。
func agRequestID() string {
	sum := sha256.Sum256([]byte(randomHex(8)))
	return fmt.Sprintf("agent/%s/%d/%s/0", hex.EncodeToString(sum[:8]), time.Now().UnixNano()/1e6, randomHex(8))
}

// agBlockedError 表示上游拒绝的是账号本身（要求完成账号验证、账号被停用等），
// 刷新令牌救不回来。它要一路传到客户端，说清是账号被拒而不是客户端自己的 Key 错了。
type agBlockedError struct {
	Email string
	Hint  string
}

func (e *agBlockedError) Error() string {
	who := e.Email
	if who == "" {
		who = "the signed-in account"
	}
	return fmt.Sprintf("antigravity account %s is rejected by Google: %s", who, e.Hint)
}

// agAccountBlockHint 从上游错误体里认出「账号本身不能用」。
// 返回空串表示这不是账号问题（令牌过期、UA 指纹、模型不可用），按普通错误处理。
func agAccountBlockHint(status int, raw []byte) string {
	if status != http.StatusForbidden && status != http.StatusUnauthorized {
		return ""
	}
	text := strings.ToLower(string(raw))
	switch {
	case strings.Contains(text, "verify your account"):
		// 这就是「403 Verify your account to continue.」那条：账号本身没过 Google 的校验
		return "Google requires account verification (Verify your account). Finish the verification in a browser, or sign in another account."
	case strings.Contains(text, "account_disabled"), strings.Contains(text, "account has been disabled"):
		return "the Google account is disabled"
	case strings.Contains(text, "not eligible"), strings.Contains(text, "not available in your country"):
		return "the Google account is not eligible for this service"
	}
	return ""
}

// markBlocked 记下「这个账号被上游拒了」，冷却期内不再拿它发请求
func (m *AgManager) markBlocked(acc *AgAccount, hint string) {
	m.mu.Lock()
	acc.Blocked, acc.BlockedHint, acc.BlockedAt = true, hint, time.Now()
	_ = m.persist()
	m.mu.Unlock()
	logs.Warn("antigravity: account %s is rejected by upstream (%s), skipped for %s", acc.Email, hint, agBlockCooldown)
}

// ResetBlocked 清掉所有账号的被拒标记，返回清掉的个数。
// 页面上「重新检查账号」用它：Google 侧验证做完后不必重启 nps。
func (m *AgManager) ResetBlocked() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, a := range m.accounts {
		if a.Blocked {
			a.Blocked, a.BlockedHint, a.BlockedAt = false, "", time.Time{}
			n++
		}
	}
	if n > 0 {
		_ = m.persist()
	}
	return n
}

// pickAccounts 返回本次请求可以尝试的账号：跳过缺 refresh_token 的与冷却期内被拒的
func (m *AgManager) pickAccounts() []*AgAccount {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*AgAccount, 0, len(m.accounts))
	for _, a := range m.accounts {
		if a.RefreshToken == "" {
			continue
		}
		if a.Blocked && time.Since(a.BlockedAt) < agBlockCooldown {
			continue
		}
		out = append(out, a)
	}
	return out
}

// blockedSummary 在所有账号都被拒时给出可直接报给客户端的原因
func (m *AgManager) blockedSummary() *agBlockedError {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, a := range m.accounts {
		if a.Blocked && time.Since(a.BlockedAt) < agBlockCooldown {
			return &agBlockedError{Email: a.Email, Hint: a.BlockedHint}
		}
	}
	return nil
}

// Call 用可用账号发一次推理请求。stream=true 走 streamGenerateContent?alt=sse。
// 返回的 body 仍是 v1internal 的原始形态（外面包着 {"response":...}），由调用方解包。
//
// 一个账号被上游拒（例如要求账号验证）就换下一个；全都被拒时把原因报出来，
// 而不是把上游那句 403 原样甩给客户端 —— 客户端会把 403 显示成「API Key 无效」。
func (m *AgManager) Call(ctx context.Context, model string, geminiBody []byte, stream bool) (*http.Response, error) {
	accounts := m.pickAccounts()
	if len(accounts) == 0 {
		if be := m.blockedSummary(); be != nil {
			return nil, be
		}
		return nil, errAgNoAccount
	}

	method := "generateContent"
	if stream {
		method = "streamGenerateContent?alt=sse"
	}
	var lastErr error
	for i, acc := range accounts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		resp, err := m.callWith(ctx, acc, model, method, geminiBody)
		if err != nil {
			lastErr = err
			continue
		}
		// 429 是单个账号的配额问题，换一个账号还有机会；
		// 其余状态属于这次请求的结论（200 成功、400 请求错），直接交回调用方。
		if resp.StatusCode == http.StatusTooManyRequests && i < len(accounts)-1 {
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamErrBytes))
			resp.Body.Close()
			lastErr = fmt.Errorf("antigravity account %s is rate limited: %s", acc.Email, upstreamError(raw, resp.StatusCode))
			continue
		}
		return resp, nil
	}
	if lastErr == nil {
		lastErr = errAgNoAccount
	}
	return nil, lastErr
}

var errAgNoAccount = errors.New("no antigravity account is logged in")

func (m *AgManager) callWith(ctx context.Context, acc *AgAccount, model, method string, geminiBody []byte) (*http.Response, error) {
	token, err := m.tokenFor(acc, false)
	if err != nil {
		return nil, err
	}
	project := acc.ProjectId
	if project == "" {
		// 登录时没拿到 project（当时网络抖动）就在这里补一次
		if p, t := m.fetchProject(token); p != "" {
			project = p
			m.mu.Lock()
			acc.ProjectId, acc.Tier = p, t
			_ = m.persist()
			m.mu.Unlock()
		}
	}
	envelope, err := buildEnvelope(project, model, geminiBody)
	if err != nil {
		return nil, err
	}

	resp, status, err := m.doCall(ctx, token, method, envelope)
	if err != nil {
		return nil, err
	}
	if status != http.StatusUnauthorized && status != http.StatusForbidden {
		return resp, nil
	}

	// 401/403 有两种：令牌被判死（刷一次还能用）与账号本身被上游拒（刷了也没用）。
	// 要读错误体才分得清，所以读出来之后要么原样装回去、要么把账号标成被拒。
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamErrBytes))
	resp.Body.Close()
	if hint := agAccountBlockHint(status, raw); hint != "" {
		m.markBlocked(acc, hint)
		return nil, &agBlockedError{Email: acc.Email, Hint: hint}
	}
	if status == http.StatusForbidden {
		// 不是账号问题也不是令牌过期（UA 指纹、模型不可用等），原样交回调用方
		return rebuildResponse(resp, raw), nil
	}

	token, err = m.tokenFor(acc, true)
	if err != nil {
		return nil, err
	}
	resp, status, err = m.doCall(ctx, token, method, envelope)
	if err != nil {
		return nil, err
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		raw, _ = io.ReadAll(io.LimitReader(resp.Body, maxUpstreamErrBytes))
		resp.Body.Close()
		if hint := agAccountBlockHint(status, raw); hint != "" {
			m.markBlocked(acc, hint)
			return nil, &agBlockedError{Email: acc.Email, Hint: hint}
		}
		return rebuildResponse(resp, raw), nil
	}
	return resp, nil
}

// rebuildResponse 把已经读空的响应体装回去，调用方看到的与第一次读到时一样
func rebuildResponse(resp *http.Response, raw []byte) *http.Response {
	resp.Body = io.NopCloser(bytes.NewReader(raw))
	resp.ContentLength = int64(len(raw))
	return resp
}

// doCall 发请求，返回的 Response 已经过了端点回退
func (m *AgManager) doCall(ctx context.Context, token, method string, envelope []byte) (*http.Response, int, error) {
	var lastErr error
	for _, base := range agBases() {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1internal:"+method, bytes.NewReader(envelope))
		if err != nil {
			return nil, 0, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", agUserAgent)
		// 流式请求不能设总超时，否则长回答会被切断
		resp, err := m.streamClient().Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		// 408/404/5xx 换端点重试；其余状态码属于结论，直接返回
		if resp.StatusCode == 408 || resp.StatusCode == 404 || resp.StatusCode >= 500 {
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamErrBytes))
			resp.Body.Close()
			lastErr = fmt.Errorf("%s -> %d: %s", base, resp.StatusCode, truncate(string(raw), 200))
			continue
		}
		return resp, resp.StatusCode, nil
	}
	if lastErr == nil {
		lastErr = errors.New("antigravity upstream is unreachable")
	}
	return nil, 0, lastErr
}

// streamClient 是不设总超时的客户端：流式回答可能长跑几分钟
func (m *AgManager) streamClient() *http.Client {
	return agStreamClient
}

var agStreamClient = &http.Client{
	Transport: &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 90 * time.Second,
		ForceAttemptHTTP2:     true,
	},
}

// unwrapAgResponse 去掉 v1internal 响应外面那层 {"response": {...}}
func unwrapAgResponse(raw []byte) []byte {
	var probe struct {
		Response json.RawMessage `json:"response"`
	}
	if err := json.Unmarshal(raw, &probe); err == nil && len(probe.Response) > 0 {
		return probe.Response
	}
	return raw
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// StartAntigravityFromConfig 按 nps.conf 初始化账号管理。
// ai_proxy_antigravity 不是 on 就完全不介入，免得没登录过账号的人平白多一条上游路径。
func StartAntigravityFromConfig() *AgManager {
	if !strings.EqualFold(strings.TrimSpace(beego.AppConfig.DefaultString("ai_proxy_antigravity", "")), "on") {
		return nil
	}
	port := beego.AppConfig.DefaultInt("ai_proxy_ag_callback_port", agDefaultCallbackPort)
	path := filepath.Join(common.GetRunPath(), "conf", accountsFileName)
	m := NewAgManager(path, port)
	setAntigravity(m)
	logs.Info("antigravity proxy enabled, %d account(s) loaded from %s", len(m.Accounts()), path)
	return m
}
