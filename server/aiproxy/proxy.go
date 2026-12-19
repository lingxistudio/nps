package aiproxy

// AI 反向代理：一个独立端口，同时提供两组入口
//   - /v1/chat/completions、/v1/models：OpenAI 格式，内部翻译成 Gemini 的 generateContent
//   - /v1beta/*：原样反向代理到上游 Gemini，方便直接用官方 SDK / 原生接口
// 独立端口而不是挂到 web 端口下，是因为 web 管理端通常只在内网，
// 而 AI 入口要交给外部客户端（Cursor、Cherry Studio、脚本）用。

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"ehang.io/nps/lib/common"
	"github.com/astaxie/beego/logs"
)

// maxUpstreamErrBytes 上游错误体最多读这么多，避免把一大坨 HTML 灌给客户端
const maxUpstreamErrBytes = 8 << 10

// modelsCacheTTL 模型列表的缓存时间：模型清单很少变，没必要每个请求都去问上游
const modelsCacheTTL = 5 * time.Minute

// current 保存正在运行的实例，给管理页取状态用。
// go.mod 的版本是 1.15，用不了 atomic.Pointer[T]，一把读写锁足够。
var (
	currentMu    sync.RWMutex
	currentProxy *Proxy
)

// Current 返回当前运行的代理，未启用时为 nil
func Current() *Proxy {
	currentMu.RLock()
	defer currentMu.RUnlock()
	return currentProxy
}

func setCurrent(p *Proxy) {
	currentMu.Lock()
	currentProxy = p
	currentMu.Unlock()
}

// proxyAuth 是可以在后台热改的三项访问控制。单独放一处而不是改 p.cfg，
// 避免热更新与请求路径读同一份 Config 出现数据竞争。
type proxyAuth struct {
	key   string
	token string
	allow *common.IPList
}

type Proxy struct {
	cfg    Config
	stats  *Stats
	allow  *common.IPList
	client *http.Client
	// ag 是已登录的 Antigravity 账号管理；为 nil 表示这条路没启用
	ag *AgManager
	// keys 是下游 API Key 表（多 key 管理）；为 nil 表示未启用该功能
	keys *KeyManager

	authMu sync.RWMutex
	auth   proxyAuth

	modelsMu  sync.Mutex
	models    []openAIModelCard
	modelsAt  time.Time
	modelsErr string
	started   time.Time

	server   *http.Server
	listener net.Listener
}

// New 构造一个代理，不做监听。cfg 需已通过校验。
func New(cfg Config) *Proxy {
	transport := &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 90 * time.Second,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		ForceAttemptHTTP2:     true,
	}
	return &Proxy{
		cfg:    cfg,
		stats:  NewStats(recentLimit),
		client: &http.Client{Transport: transport},
		ag:     GetAntigravity(),
		keys:   GetKeyManager(),
		auth: proxyAuth{
			key:   cfg.Key,
			token: cfg.Token,
			allow: common.NewIPList(cfg.AllowIP),
		},
		started: time.Now(),
	}
}

// authState 读出当前生效的上游 key、客户端令牌与来源白名单
func (p *Proxy) authState() (key, token string, allow *common.IPList) {
	p.authMu.RLock()
	defer p.authMu.RUnlock()
	return p.auth.key, p.auth.token, p.auth.allow
}

// UpdateAuth 热更新上游 Gemini key、客户端令牌与来源白名单，不需要重启 nps。
// 空字符串表示清掉该项（例如改用 Antigravity 账号后把 ai_proxy_key 留空）。
func (p *Proxy) UpdateAuth(key, token, allowIP string) {
	p.authMu.Lock()
	p.auth = proxyAuth{
		key:   strings.TrimSpace(key),
		token: strings.TrimSpace(token),
		allow: common.NewIPList(allowIP),
	}
	p.authMu.Unlock()
}

// Config 返回实际生效的配置（key 已脱敏，可以安全地给页面用）
func (p *Proxy) Config() Config {
	key, token, _ := p.authState()
	c := p.cfg
	c.Key, c.Token = key, token
	if c.Key != "" {
		c.Key = MaskKey(c.Key)
	}
	if c.Token != "" {
		c.Token = MaskKey(c.Token)
	}
	return c
}

// Stats 返回统计器
func (p *Proxy) Stats() *Stats {
	return p.stats
}

// StartedAt 返回启动时间
func (p *Proxy) StartedAt() time.Time {
	return p.started
}

// Upstream 返回上游地址，页面上要显示
func (p *Proxy) Upstream() string {
	return p.cfg.Upstream
}

// HasKey 表示是否配置了上游 key
func (p *Proxy) HasKey() bool {
	key, _, _ := p.authState()
	return key != ""
}

// HasToken 表示是否要求下游出示令牌
func (p *Proxy) HasToken() bool {
	_, token, _ := p.authState()
	return token != ""
}

// ListenAddr 返回实际监听地址，管理页拼 base_url 用
func (p *Proxy) ListenAddr() string {
	if p.listener != nil {
		return p.listener.Addr().String()
	}
	return p.cfg.Address()
}

// DefaultModel 返回默认模型
func (p *Proxy) DefaultModel() string {
	return p.cfg.Model
}

// Close 停止监听。
func (p *Proxy) Close() error {
	if p == nil || p.server == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return p.server.Shutdown(ctx)
}

// StartFromConfig 按 nps.conf 启动代理。返回 nil 表示未启用或启动失败。
// 任何问题都只打日志：AI 反代是附加功能，不能把 nps 主功能一起拖下去。
func StartFromConfig() *Proxy {
	cfg, err := FromAppConfig()
	if err != nil {
		logs.Error("ai proxy is not started: %s", err.Error())
		return nil
	}
	if !cfg.Enabled() {
		return nil
	}
	p := New(cfg)
	addr := cfg.Address()
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		logs.Error("ai proxy cannot listen on %s (%s); change ai_proxy_port or free the port, nps keeps running", addr, err.Error())
		return nil
	}
	p.listener = ln
	p.server = &http.Server{
		Handler:           p,
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	go func() {
		if err := p.server.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logs.Error("ai proxy stopped: %s", err.Error())
		}
	}()
	setCurrent(p)
	logs.Info("ai proxy listening on %s, upstream %s, openai base_url http://%s/v1", addr, cfg.Upstream, addr)
	return p
}

// ServeHTTP 分发请求。路径前缀同时兼容带 /v1 和不带 /v1 的写法，
// 因为不同客户端把 base_url 配成 http://host:port 或 http://host:port/v1 的都有。
func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimSuffix(r.URL.Path, "/")
	switch {
	case path == "/healthz":
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"status":   "ok",
			"upstream": p.cfg.Upstream,
			"uptime":   int64(time.Since(p.started).Seconds()),
		})
		return
	case strings.HasSuffix(path, "/chat/completions"):
		p.handleChat(w, r)
		return
	case strings.HasSuffix(path, "/models"):
		p.handleModels(w, r)
		return
	case strings.HasSuffix(path, "/embeddings"):
		writeOpenAIError(w, http.StatusNotImplemented,
			"embeddings is not translated here; call /v1beta/models/<model>:embedContent directly", "invalid_request_error", "")
		return
	}
	if idx := strings.Index(path, "/v1beta/"); idx == 0 || idx > 0 {
		p.handlePassthrough(w, r, path[idx:])
		return
	}
	writeOpenAIError(w, http.StatusNotFound, "unknown endpoint: "+r.URL.Path, "invalid_request_error", "")
}

// authorize 依次做来源校验、令牌校验，并取出上游 key。
// 返回的 key 为空表示客户端必须自己在请求头里带 Gemini key。
//
// 下游凭据有两个来源，是「或」的关系：ai_proxy_token（单个共享令牌）与
// API Key 管理里启用的 key（多把、可单独停用）。配了其中任何一个，
// 请求就必须带有效凭据；都没配时保持原来的行为。
func (p *Proxy) authorize(r *http.Request, w http.ResponseWriter) (string, bool) {
	key, token, allow := p.authState()
	ip := clientIP(r)
	if !allow.Empty() && !allow.Contains(ip) {
		writeOpenAIError(w, http.StatusForbidden, "source address is not allowed, check ai_proxy_allow_ip", "permission_error", "ip_not_allowed")
		return "", false
	}

	presented := bearerToken(r)
	keys := p.keys
	// 只要配了共享令牌或 key 表里还有条目（哪怕全被停用）就必须出示有效凭据：
	// 否则把最后一把 key 停用后代理会变成不校验，反而比停用前更开放。
	if token != "" || (keys != nil && keys.Count() > 0) {
		byToken := token != "" && subtle.ConstantTimeCompare([]byte(presented), []byte(token)) == 1
		byKey := keys != nil && keys.Verify(presented)
		if !byToken && !byKey {
			writeOpenAIError(w, http.StatusUnauthorized,
				"invalid api key, send it as 'Authorization: Bearer <key>' (ai_proxy_token, or a key created on the AI proxy page)",
				"authentication_error", "invalid_api_key")
			return "", false
		}
		if byKey {
			keys.Touch(presented)
		}
		// 已确认这是本服务的凭据，后面不能再当上游 Gemini key 用
		presented = ""
	}
	if key != "" {
		return key, true
	}
	// 没配上游 key 时允许透传客户端自带的 Gemini key：
	// 客户端用 x-api-key 传本服务的令牌、用 x-goog-api-key 传 Gemini key 就不会撞头；
	// 登录了 Antigravity 账号的话下面直接放行，两个都不用配。
	if k := strings.TrimSpace(r.Header.Get("x-goog-api-key")); k != "" {
		return k, true
	}
	if presented != "" && token == "" {
		return presented, true
	}
	// 原生 Gemini 客户端常用 ?key=... 传 key（curl 示例、部分 SDK 版本），
	// 这条兜底要放在令牌校验之后：带了 token 配置时仍然必须先过令牌。
	if k := strings.TrimSpace(r.URL.Query().Get("key")); k != "" {
		return k, true
	}
	if p.useAntigravity() {
		// 登录了 Antigravity 账号就不需要 Gemini key：请求会走账号的 OAuth token
		return "", true
	}
	writeOpenAIError(w, http.StatusUnauthorized,
		"no upstream Gemini key: set ai_proxy_key in nps.conf, or send the Gemini key in the x-goog-api-key header, or log in a Google account on the AI proxy page", "authentication_error", "missing_upstream_key")
	return "", false
}

// useAntigravity 表示这次请求能否走 Antigravity 账号那条路上游
func (p *Proxy) useAntigravity() bool {
	return p.ag != nil && p.ag.Ready()
}

// resolveModelName 合并两条上游的模型解析：
// 有 Antigravity 账号时先按账号的模型清单匹配（gemini-3.* / claude-*），
// 认不出来才退回 Gemini 的别名表。
func (p *Proxy) resolveModelName(name string) string {
	if p.useAntigravity() {
		if m := p.ag.ResolveModel(name); m != "" {
			return m
		}
	}
	return p.cfg.resolveModel(name)
}

// handleChat 处理 OpenAI 格式的对话请求
func (p *Proxy) handleChat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeOpenAIError(w, http.StatusMethodNotAllowed, "only POST is allowed", "invalid_request_error", "")
		return
	}
	key, ok := p.authorize(r, w)
	if !ok {
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, p.cfg.MaxBodyBytes+1))
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "cannot read request body", "invalid_request_error", "")
		return
	}
	if int64(len(body)) > p.cfg.MaxBodyBytes {
		writeOpenAIError(w, http.StatusRequestEntityTooLarge,
			fmt.Sprintf("request body exceeds %d bytes, raise ai_proxy_max_body", p.cfg.MaxBodyBytes), "invalid_request_error", "")
		return
	}
	var req openAIChatRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "malformed JSON body: "+err.Error(), "invalid_request_error", "")
		return
	}
	model := p.resolveModelName(req.Model)
	gem, err := buildGeminiRequest(&req)
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, err.Error(), "invalid_request_error", "")
		return
	}
	payload, err := json.Marshal(gem)
	if err != nil {
		writeOpenAIError(w, http.StatusInternalServerError, "cannot encode upstream request", "server_error", "")
		return
	}
	rec := p.stats.Begin()
	rec.Client = clientIP(r).String()
	rec.Model = model
	rec.Stream = req.Stream
	rec.Endpoint = "chat/completions"
	if req.Stream {
		p.streamChat(w, r, model, key, payload, rec, req.StreamOptions)
		return
	}
	p.completeChat(w, r, model, key, payload, rec)
}

// completeChat 处理非流式请求
func (p *Proxy) completeChat(w http.ResponseWriter, r *http.Request, model, key string, payload []byte, rec *Record) {
	ctx, cancel := context.WithTimeout(r.Context(), p.cfg.Timeout)
	defer cancel()
	resp, err := p.callModel(ctx, model, key, payload, false)
	if err != nil {
		p.writeCallError(w, rec, err)
		return
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		p.stats.Finish(rec, http.StatusBadGateway, err.Error())
		writeOpenAIError(w, http.StatusBadGateway, "cannot read upstream response: "+err.Error(), "server_error", "")
		return
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := upstreamError(raw, resp.StatusCode)
		p.stats.Finish(rec, resp.StatusCode, msg)
		writeOpenAIError(w, resp.StatusCode, msg, upstreamErrorType(resp.StatusCode), "")
		return
	}
	var g geminiResponse
	// Antigravity 的响应外面还包一层 {"response": ...}，Gemini 官方没有这层，
	// unwrapAgResponse 对两种形态都成立
	if err := json.Unmarshal(unwrapAgResponse(raw), &g); err != nil {
		p.stats.Finish(rec, http.StatusBadGateway, "malformed upstream response")
		writeOpenAIError(w, http.StatusBadGateway, "malformed upstream response: "+err.Error(), "server_error", "")
		return
	}
	out := g.toOpenAI(model, newCompletionId(), time.Now().Unix())
	rec.Prompt = g.UsageMetadata.PromptTokenCount
	rec.Completion = g.UsageMetadata.CandidatesTokenCount
	p.stats.Finish(rec, http.StatusOK, "")
	writeJSON(w, http.StatusOK, out)
}

// streamChat 处理流式请求：把 Gemini 的 SSE 逐块改写成 OpenAI 的 chunk
func (p *Proxy) streamChat(w http.ResponseWriter, r *http.Request, model, key string, payload []byte, rec *Record, opts *openAIStreamOptions) {
	resp, err := p.callModel(r.Context(), model, key, payload, true)
	if err != nil {
		p.writeCallError(w, rec, err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamErrBytes))
		msg := upstreamError(raw, resp.StatusCode)
		p.stats.Finish(rec, resp.StatusCode, msg)
		writeOpenAIError(w, resp.StatusCode, msg, upstreamErrorType(resp.StatusCode), "")
		return
	}

	flusher, _ := w.(http.Flusher)
	header := w.Header()
	header.Set("Content-Type", "text/event-stream; charset=utf-8")
	header.Set("Cache-Control", "no-cache")
	header.Set("Connection", "keep-alive")
	// 关掉 nginx 的缓冲，否则流式响应会被攒成一整块
	header.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	id := newCompletionId()
	created := time.Now().Unix()
	// 先补一块 role，客户端靠它把后续内容拼到同一条回复上
	writeSSEChunk(w, flusher, &openAIChoice{Index: 0, Delta: &openAIMsg{Role: "assistant"}}, id, model, created)

	var (
		finish    string
		prompt    int
		completes int
		hasTool   bool
		writeErr  error
		// 签名可能比 functionCall 先到（挂在文本或思考 part 上），暂存给下一个工具调用；
		// 一个工具轮只带一个签名，发过就不再给后续 tool_call 捎带
		pendingSig  string
		sigAssigned bool
	)
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 32<<10), 4<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		data := strings.TrimPrefix(line, "data:")
		data = strings.TrimSpace(data)
		if data == "" || data == "[DONE]" {
			continue
		}
		var chunk geminiResponse
		if err := json.Unmarshal(unwrapAgResponse([]byte(data)), &chunk); err != nil {
			// 单块解析失败不终止整条流：丢掉这一块比让用户重新生成便宜
			continue
		}
		if chunk.UsageMetadata.PromptTokenCount > 0 {
			prompt = chunk.UsageMetadata.PromptTokenCount
		}
		if chunk.UsageMetadata.CandidatesTokenCount > 0 {
			completes = chunk.UsageMetadata.CandidatesTokenCount
		}
		for _, cand := range chunk.Candidates {
			if cand.FinishReason != "" {
				finish = cand.FinishReason
			}
			for _, part := range cand.Content.Parts {
				if s := part.signature(); s != "" {
					pendingSig = s
				}
				if part.Text != "" && !part.Thought {
					if writeErr = writeSSEChunk(w, flusher, &openAIChoice{Index: 0, Delta: &openAIMsg{Role: "assistant", Content: part.Text}}, id, model, created); writeErr != nil {
						break
					}
				}
				if part.FunctionCall != nil {
					hasTool = true
					args := string(part.FunctionCall.Args)
					if args == "" {
						args = "{}"
					}
					// 签名编进 id 带给客户端，工具轮回来时再还原到 part 上
					sig := ""
					if !sigAssigned {
						sig = part.signature()
						if sig == "" {
							sig = pendingSig
						}
						if sig != "" {
							sigAssigned = true
							pendingSig = ""
						}
					}
					delta := &openAIMsg{Role: "assistant", ToolCalls: []openAIToolCall{{
						Id:       newToolCallId(sig),
						Type:     "function",
						Function: openAIToolCallFuncArg{Name: part.FunctionCall.Name, Arguments: args},
					}}}
					if writeErr = writeSSEChunk(w, flusher, &openAIChoice{Index: 0, Delta: delta}, id, model, created); writeErr != nil {
						break
					}
				}
			}
			if writeErr != nil {
				break
			}
		}
		if writeErr != nil {
			break
		}
	}
	if err := scanner.Err(); err != nil && writeErr == nil && !errors.Is(err, context.Canceled) {
		writeErr = err
	}
	if writeErr != nil {
		// 客户端断开（写失败）是常态，不算错误，只记一条便于排查
		p.stats.Finish(rec, http.StatusOK, "")
		rec.Prompt, rec.Completion = prompt, completes
		return
	}

	reason := geminiFinishToOpenAI(finish, hasTool)
	writeSSEChunk(w, flusher, &openAIChoice{Index: 0, Delta: &openAIMsg{Role: "assistant"}, FinishReason: &reason}, id, model, created)
	if opts != nil && opts.IncludeUsage {
		usage := &openAIUsage{PromptTokens: prompt, CompletionTokens: completes, TotalTokens: prompt + completes}
		writeSSE(w, flusher, map[string]interface{}{
			"id": id, "object": "chat.completion.chunk", "created": created,
			"model": model, "choices": []interface{}{}, "usage": usage,
		})
	}
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
	flusher.Flush()
	rec.Prompt, rec.Completion = prompt, completes
	p.stats.Finish(rec, http.StatusOK, "")
}

// handleModels 返回 OpenAI 格式的模型列表，下游据此填下拉框
func (p *Proxy) handleModels(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeOpenAIError(w, http.StatusMethodNotAllowed, "only GET is allowed", "invalid_request_error", "")
		return
	}
	key, ok := p.authorize(r, w)
	if !ok {
		return
	}
	rec := p.stats.Begin()
	rec.Client = clientIP(r).String()
	rec.Endpoint = "models"
	models, err := p.listModels(r.Context(), key)
	if err != nil {
		p.stats.Finish(rec, http.StatusOK, err.Error())
	} else {
		p.stats.Finish(rec, http.StatusOK, "")
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"object": "list", "data": models})
}

// listModels 拉上游模型列表并缓存；上游不可用时退回内置别名表，
// 保证客户端在断网 / key 失效时仍能把界面渲染出来。
func (p *Proxy) listModels(ctx context.Context, key string) ([]openAIModelCard, error) {
	// Antigravity 账号登录时就把模型清单存下来了，直接用它，不再去打 Gemini 的 /models
	if p.useAntigravity() {
		names := p.ag.Models()
		if len(names) == 0 {
			// 登录时没拉到清单（网络抖动或上游改版）就在这里补一次；
			// EnsureModels 自带一分钟冷却，不会被客户端每次 /v1/models 打穿
			if fresh, err := p.ag.EnsureModels(); err == nil && len(fresh) > 0 {
				names = fresh
			}
		}
		if len(names) > 0 {
			out := make([]openAIModelCard, 0, len(names))
			for _, id := range names {
				out = append(out, openAIModelCard{Id: id, Object: "model", Created: p.started.Unix(), OwnedBy: "google"})
			}
			return out, nil
		}
	}
	p.modelsMu.Lock()
	defer p.modelsMu.Unlock()
	if len(p.models) > 0 && time.Since(p.modelsAt) < modelsCacheTTL {
		return p.models, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	resp, err := p.upstream(ctx, http.MethodGet, "/models?pageSize=1000", key, nil)
	if err != nil {
		p.modelsErr = err.Error()
		return p.fallbackModels(), err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err := errors.New(upstreamError(raw, resp.StatusCode))
		p.modelsErr = err.Error()
		return p.fallbackModels(), err
	}
	var body struct {
		Models []struct {
			Name                       string   `json:"name"`
			DisplayName                string   `json:"displayName"`
			SupportedGenerationMethods []string `json:"supportedGenerationMethods"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		p.modelsErr = err.Error()
		return p.fallbackModels(), err
	}
	out := make([]openAIModelCard, 0, len(body.Models))
	for _, m := range body.Models {
		if !supportsGenerateContent(m.SupportedGenerationMethods) {
			continue
		}
		out = append(out, openAIModelCard{
			Id:      strings.TrimPrefix(m.Name, "models/"),
			Object:  "model",
			Created: p.started.Unix(),
			OwnedBy: "google",
		})
	}
	if len(out) == 0 {
		err := errors.New("upstream returned no text model")
		p.modelsErr = err.Error()
		return p.fallbackModels(), err
	}
	p.models, p.modelsAt, p.modelsErr = out, time.Now(), ""
	return out, nil
}

// fallbackModels 是上游不可用时的兜底列表：内置别名 + 默认模型
func (p *Proxy) fallbackModels() []openAIModelCard {
	seen := make(map[string]bool)
	out := make([]openAIModelCard, 0, len(modelAliases)+1)
	add := func(id string) {
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		out = append(out, openAIModelCard{Id: id, Object: "model", Created: p.started.Unix(), OwnedBy: "google"})
	}
	add(p.cfg.Model)
	for alias := range modelAliases {
		add(alias)
	}
	return out
}

// ModelsError 返回最近一次拉取模型列表的错误，管理页显示用
func (p *Proxy) ModelsError() string {
	p.modelsMu.Lock()
	defer p.modelsMu.Unlock()
	return p.modelsErr
}

func supportsGenerateContent(methods []string) bool {
	if len(methods) == 0 {
		// 老版本上游不返回这个字段，按可用处理，交由真正的请求去报错
		return true
	}
	for _, m := range methods {
		if m == "generateContent" || m == "streamGenerateContent" {
			return true
		}
	}
	return false
}

// handlePassthrough 把 /v1beta/* 原样转给上游，只在缺少 key 时补上，
// 响应体直接流式搬过去，不做解析——这条路是给原生 Gemini SDK 用的逃生口。
func (p *Proxy) handlePassthrough(w http.ResponseWriter, r *http.Request, path string) {
	// 透传路径同样要过来源与令牌校验。这里曾经只在「缺 key 或缺 token」时才检查，
	// 于是同时配好 ai_proxy_key 与 ai_proxy_token 之后，任何人拿一个错令牌就能
	// 借这条通道白用收费的上游 key —— 任何情况下都必须先 authorize。
	key, ok := p.authorize(r, w)
	if !ok {
		return
	}
	rec := p.stats.Begin()
	rec.Client = clientIP(r).String()
	rec.Endpoint = strings.TrimPrefix(path, "/v1beta")
	var body []byte
	if r.Body != nil && r.Method != http.MethodGet {
		body, _ = io.ReadAll(io.LimitReader(r.Body, p.cfg.MaxBodyBytes))
	}
	if q := r.URL.RawQuery; q != "" {
		path += "?" + q
	}
	resp, err := p.upstream(r.Context(), r.Method, strings.TrimPrefix(path, "/v1beta"), key, body)
	if err != nil {
		p.stats.Finish(rec, http.StatusBadGateway, err.Error())
		writeOpenAIError(w, http.StatusBadGateway, "upstream request failed: "+err.Error(), "server_error", "")
		return
	}
	defer resp.Body.Close()
	for k, v := range resp.Header {
		if strings.EqualFold(k, "Content-Length") || strings.EqualFold(k, "Connection") {
			continue
		}
		w.Header()[k] = v
	}
	w.WriteHeader(resp.StatusCode)
	var copyErr error
	if isEventStream(resp.Header) {
		// SSE 必须逐块刷出：io.Copy 会攒到 bufio 的 4KB 才真正写出，
		// 而上游两个 token 之间可能隔好几秒，客户端那边就变成「等全部结束才收到」，
		// 原生的流式输出等于没了。这里读一块刷一块。
		flusher, _ := w.(http.Flusher)
		buf := make([]byte, 16<<10)
		for {
			n, rerr := resp.Body.Read(buf)
			if n > 0 {
				if _, werr := w.Write(buf[:n]); werr != nil {
					copyErr = werr
					break
				}
				if flusher != nil {
					flusher.Flush()
				}
			}
			if rerr != nil {
				if !errors.Is(rerr, io.EOF) {
					copyErr = rerr
				}
				break
			}
		}
	} else {
		_, copyErr = io.Copy(w, resp.Body)
	}
	if copyErr != nil && !errors.Is(copyErr, context.Canceled) {
		p.stats.Finish(rec, resp.StatusCode, copyErr.Error())
		return
	}
	if resp.StatusCode >= 300 {
		p.stats.Finish(rec, resp.StatusCode, fmt.Sprintf("upstream returned %d", resp.StatusCode))
		return
	}
	p.stats.Finish(rec, resp.StatusCode, "")
}

// isEventStream 判断上游响应是否为 SSE。只对这种响应逐块刷出，
// 普通下载仍走 io.Copy，避免大文件被切成小块拖慢速度。
func isEventStream(h http.Header) bool {
	return strings.Contains(strings.ToLower(h.Get("Content-Type")), "text/event-stream")
}

// callModel 按当前可用的上游发一次推理请求：
// 有 Antigravity 账号就走 v1internal 信封（不需要 Gemini key），
// 否则走 Gemini 官方端点。两条路的响应都交给上层统一解包。
func (p *Proxy) callModel(ctx context.Context, model, key string, payload []byte, stream bool) (*http.Response, error) {
	if p.useAntigravity() {
		resp, err := p.ag.Call(ctx, model, payload, stream)
		if err != nil {
			return nil, err
		}
		return resp, nil
	}
	if stream {
		return p.upstream(ctx, http.MethodPost, "/models/"+model+":streamGenerateContent?alt=sse", key, payload)
	}
	return p.upstream(ctx, http.MethodPost, "/models/"+model+":generateContent", key, payload)
}

// upstream 发一次上游请求。path 以 / 开头，例如 /models/x:generateContent。
func (p *Proxy) upstream(ctx context.Context, method, path, key string, body []byte) (*http.Response, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	url := p.upstreamURL(path)
	req, err := http.NewRequestWithContext(ctx, method, url, reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		req.Header.Set("x-goog-api-key", key)
	}
	req.Header.Set("User-Agent", "nps-aiproxy")
	return p.client.Do(req)
}

// upstreamURL 拼接上游地址。/v1beta 只补一次，配置里带 // 结尾也不会拼出双斜杠。
func (p *Proxy) upstreamURL(path string) string {
	base := strings.TrimRight(p.cfg.Upstream, "/")
	if !strings.HasSuffix(base, "/v1beta") && !strings.HasSuffix(base, "/v1") {
		base += "/v1beta"
	}
	return base + "/" + strings.TrimLeft(path, "/")
}

// writeSSEChunk 写一条 OpenAI 流式块
func writeSSEChunk(w io.Writer, flusher http.Flusher, choice *openAIChoice, id, model string, created int64) error {
	payload := map[string]interface{}{
		"id":      id,
		"object":  "chat.completion.chunk",
		"created": created,
		"model":   model,
		"choices": []interface{}{choice},
	}
	return writeSSE(w, flusher, payload)
}

func writeSSE(w io.Writer, flusher http.Flusher, payload interface{}) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if _, err := w.Write([]byte("data: ")); err != nil {
		return err
	}
	if _, err := w.Write(b); err != nil {
		return err
	}
	if _, err := w.Write([]byte("\n\n")); err != nil {
		return err
	}
	if flusher != nil {
		flusher.Flush()
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, payload interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	_ = enc.Encode(payload)
}

// writeOpenAIError 用 OpenAI 的错误结构返回，客户端才能按自己的规则提示
func writeOpenAIError(w http.ResponseWriter, status int, message, typ, code string) {
	if typ == "" {
		typ = "server_error"
	}
	writeJSON(w, status, openAIErrorBody{Error: openAIErrorDetail{
		Message: message,
		Type:    typ,
		Code:    code,
	}})
}

// writeCallError 把上游调用失败翻译成客户端能看懂的 OpenAI 错误。
// 账号被 Google 拒要单独报：客户端把 401/403 一律显示成「API Key 无效」，
// 而这时客户端的 key 是好的，问题在上游账号，用 502 + 单独的错误码说清楚。
func (p *Proxy) writeCallError(w http.ResponseWriter, rec *Record, err error) {
	var blocked *agBlockedError
	if errors.As(err, &blocked) {
		msg := "Google rejected the signed-in Antigravity account"
		if blocked.Email != "" {
			msg += " " + blocked.Email
		}
		if blocked.Hint != "" {
			msg += ": " + blocked.Hint
		}
		msg += " Sign in another Google account on the AI proxy page, or recheck accounts after finishing the verification."
		p.stats.Finish(rec, http.StatusBadGateway, msg)
		writeOpenAIError(w, http.StatusBadGateway, msg, "upstream_error", agBlockedCode)
		return
	}
	p.stats.Finish(rec, http.StatusBadGateway, err.Error())
	writeOpenAIError(w, http.StatusBadGateway, "upstream request failed: "+err.Error(), "server_error", "")
}

// upstreamError 从上游错误体里取出可读的 message
func upstreamError(raw []byte, status int) string {
	var body struct {
		Error struct {
			Message string `json:"message"`
			Status  string `json:"status"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &body); err == nil && body.Error.Message != "" {
		return body.Error.Message
	}
	text := strings.TrimSpace(string(raw))
	if len(text) > 300 {
		text = text[:300] + "..."
	}
	if text == "" {
		return fmt.Sprintf("upstream returned %d", status)
	}
	return fmt.Sprintf("upstream returned %d: %s", status, text)
}

func upstreamErrorType(status int) string {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return "authentication_error"
	case status == http.StatusTooManyRequests:
		return "rate_limit_error"
	case status >= 400 && status < 500:
		return "invalid_request_error"
	}
	return "server_error"
}

func bearerToken(r *http.Request) string {
	h := strings.TrimSpace(r.Header.Get("Authorization"))
	if h == "" {
		return strings.TrimSpace(r.Header.Get("x-api-key"))
	}
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return h
}

// clientIP 取来源地址。这里不用 X-Forwarded-For：
// 那是个可以随便伪造的头，反代在后面时按 nginx 的地址记录更实在。
func clientIP(r *http.Request) net.IP {
	host := r.RemoteAddr
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	if ip == nil {
		return net.IPv4zero
	}
	return ip
}

// MaskKey 只保留头尾各 4 位，页面展示用
func MaskKey(k string) string {
	if len(k) <= 8 {
		return strings.Repeat("*", len(k))
	}
	return k[:4] + strings.Repeat("*", len(k)-8) + k[len(k)-4:]
}
