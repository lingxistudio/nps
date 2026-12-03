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

type Proxy struct {
	cfg    Config
	stats  *Stats
	allow  *common.IPList
	client *http.Client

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
		cfg:     cfg,
		stats:   NewStats(recentLimit),
		allow:   common.NewIPList(cfg.AllowIP),
		client:  &http.Client{Transport: transport},
		started: time.Now(),
	}
}

// Config 返回实际生效的配置（key 已脱敏，可以安全地给页面用）
func (p *Proxy) Config() Config {
	c := p.cfg
	if c.Key != "" {
		c.Key = maskKey(c.Key)
	}
	if c.Token != "" {
		c.Token = maskKey(c.Token)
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
	return p.cfg.Key != ""
}

// HasToken 表示是否要求下游出示令牌
func (p *Proxy) HasToken() bool {
	return p.cfg.Token != ""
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
func (p *Proxy) authorize(r *http.Request, w http.ResponseWriter) (string, bool) {
	ip := clientIP(r)
	if !p.allow.Empty() && !p.allow.Contains(ip) {
		writeOpenAIError(w, http.StatusForbidden, "source address is not allowed, check ai_proxy_allow_ip", "permission_error", "ip_not_allowed")
		return "", false
	}
	if p.cfg.Token != "" {
		token := bearerToken(r)
		if subtle.ConstantTimeCompare([]byte(token), []byte(p.cfg.Token)) != 1 {
			writeOpenAIError(w, http.StatusUnauthorized, "invalid api key, send it as 'Authorization: Bearer <ai_proxy_token>'", "authentication_error", "invalid_api_key")
			return "", false
		}
	}
	if p.cfg.Key != "" {
		return p.cfg.Key, true
	}
	// 没配上游 key 时允许透传客户端自带的 Gemini key，
	// 但令牌校验开启时这个头已经被占用，配置校验阶段已经拒绝了这种组合。
	if k := strings.TrimSpace(r.Header.Get("x-goog-api-key")); k != "" {
		return k, true
	}
	if t := bearerToken(r); t != "" && p.cfg.Token == "" {
		return t, true
	}
	// 原生 Gemini 客户端常用 ?key=... 传 key（curl 示例、部分 SDK 版本），
	// 这条兜底要放在令牌校验之后：带了 token 配置时仍然必须先过令牌。
	if k := strings.TrimSpace(r.URL.Query().Get("key")); k != "" {
		return k, true
	}
	writeOpenAIError(w, http.StatusUnauthorized,
		"no upstream Gemini key: set ai_proxy_key in nps.conf, or send the Gemini key in the x-goog-api-key header", "authentication_error", "missing_upstream_key")
	return "", false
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
	model := p.cfg.resolveModel(req.Model)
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
	resp, err := p.upstream(ctx, http.MethodPost, "/models/"+model+":generateContent", key, payload)
	if err != nil {
		p.stats.Finish(rec, http.StatusBadGateway, err.Error())
		writeOpenAIError(w, http.StatusBadGateway, "upstream request failed: "+err.Error(), "server_error", "")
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
	if err := json.Unmarshal(raw, &g); err != nil {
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
	resp, err := p.upstream(r.Context(), http.MethodPost, "/models/"+model+":streamGenerateContent?alt=sse", key, payload)
	if err != nil {
		p.stats.Finish(rec, http.StatusBadGateway, err.Error())
		writeOpenAIError(w, http.StatusBadGateway, "upstream request failed: "+err.Error(), "server_error", "")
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
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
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
				if part.Text != "" {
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
					delta := &openAIMsg{Role: "assistant", ToolCalls: []openAIToolCall{{
						Id:       "call_" + randomHex(9),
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

// maskKey 只保留头尾各 4 位，页面展示用
func maskKey(k string) string {
	if len(k) <= 8 {
		return strings.Repeat("*", len(k))
	}
	return k[:4] + strings.Repeat("*", len(k)-8) + k[len(k)-4:]
}
