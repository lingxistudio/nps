package aiproxy

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeGemini 模拟 Gemini 上游，记录收到的路径与请求体，便于断言「翻译成了什么」
type fakeGemini struct {
	*httptest.Server
	mu      sync.Mutex
	paths   []string
	queries []string
	bodies  []string
	status  int
	reply   string
	stream  []string
}

func newFakeGemini(t *testing.T) *fakeGemini {
	t.Helper()
	f := &fakeGemini{
		status: http.StatusOK,
		reply:  `{"candidates":[{"content":{"role":"model","parts":[{"text":"你好"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2,"totalTokenCount":5}}`,
		stream: []string{
			`{"candidates":[{"content":{"role":"model","parts":[{"text":"你"}]}}]}`,
			`{"candidates":[{"content":{"role":"model","parts":[{"text":"好"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2,"totalTokenCount":5}}`,
		},
	}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.paths = append(f.paths, r.URL.Path)
		f.queries = append(f.queries, r.URL.RawQuery)
		f.bodies = append(f.bodies, string(body))
		status, reply, stream := f.status, f.reply, f.stream
		f.mu.Unlock()

		if strings.HasSuffix(r.URL.Path, "/models") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"models":[
				{"name":"models/gemini-2.5-flash","supportedGenerationMethods":["generateContent","streamGenerateContent"]},
				{"name":"models/text-embedding-004","supportedGenerationMethods":["embedContent"]}]}`)
			return
		}
		if status != http.StatusOK {
			w.WriteHeader(status)
			_, _ = io.WriteString(w, `{"error":{"code":429,"message":"quota exceeded","status":"RESOURCE_EXHAUSTED"}}`)
			return
		}
		if strings.Contains(r.URL.Path, "streamGenerateContent") {
			w.Header().Set("Content-Type", "text/event-stream")
			for _, chunk := range stream {
				_, _ = fmt.Fprintf(w, "data: %s\n\n", chunk)
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeGemini) lastPath() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.paths) == 0 {
		return ""
	}
	return f.paths[len(f.paths)-1]
}

func (f *fakeGemini) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.paths)
}

func (f *fakeGemini) lastQuery() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.queries) == 0 {
		return ""
	}
	return f.queries[len(f.queries)-1]
}

func (f *fakeGemini) lastBody() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.bodies) == 0 {
		return ""
	}
	return f.bodies[len(f.bodies)-1]
}

func newTestProxy(t *testing.T) (*Proxy, *fakeGemini) {
	t.Helper()
	up := newFakeGemini(t)
	cfg := testConfig()
	cfg.Upstream = up.URL
	return New(cfg), up
}

func doRequest(p *Proxy, method, path, body string, header map[string]string) *httptest.ResponseRecorder {
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	req.RemoteAddr = "127.0.0.1:34567"
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, req)
	return rec
}

func TestChatCompletionNonStream(t *testing.T) {
	p, up := newTestProxy(t)
	body := `{"model":"gpt-4o","messages":[{"role":"system","content":"简短"},{"role":"user","content":"打个招呼"}]}`
	rec := doRequest(p, http.MethodPost, "/v1/chat/completions", body, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var out openAIChatResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(out.Choices) != 1 || out.Choices[0].Message.Content != "你好" {
		t.Fatalf("unexpected choices: %+v", out.Choices)
	}
	if out.Usage.TotalTokens != 5 {
		t.Fatalf("usage = %+v", out.Usage)
	}
	// 别名要先落到真实模型名再发上游
	if path := up.lastPath(); !strings.Contains(path, "gemini-2.5-flash:generateContent") {
		t.Fatalf("upstream path = %s", path)
	}
	if sent := up.lastBody(); !strings.Contains(sent, `"systemInstruction"`) {
		t.Fatalf("system message not forwarded: %s", sent)
	}
	if snap := p.Stats().Snapshot(); snap.Total != 1 || snap.Failed != 0 {
		t.Fatalf("stats = %+v", snap)
	}
}

func TestChatCompletionStream(t *testing.T) {
	p, up := newTestProxy(t)
	body := `{"model":"gemini-2.5-flash","stream":true,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":"hi"}]}`
	rec := doRequest(p, http.MethodPost, "/v1/chat/completions", body, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("content type = %s", ct)
	}
	text := rec.Body.String()
	if !strings.Contains(text, `"content":"你"`) || !strings.Contains(text, `"content":"好"`) {
		t.Fatalf("stream chunks not rewritten: %s", text)
	}
	if !strings.Contains(text, `"finish_reason":"stop"`) {
		t.Fatalf("missing finish reason: %s", text)
	}
	if !strings.HasSuffix(strings.TrimSpace(text), "data: [DONE]") {
		t.Fatalf("missing [DONE]: %s", text)
	}
	if !strings.Contains(text, `"usage"`) {
		t.Fatalf("include_usage ignored: %s", text)
	}
	if path := up.lastPath(); !strings.Contains(path, "streamGenerateContent") {
		t.Fatalf("upstream path = %s", path)
	}
	// alt=sse 决定上游是否回 SSE，丢了这行整个流式就变成一次性 JSON
	if q := up.lastQuery(); !strings.Contains(q, "alt=sse") {
		t.Fatalf("upstream query = %s", q)
	}
}

func TestChatCompletionAuth(t *testing.T) {
	p, _ := newTestProxy(t)
	p.UpdateAuth(p.cfg.Key, "secret-token", p.cfg.AllowIP)
	body := `{"messages":[{"role":"user","content":"hi"}]}`

	if rec := doRequest(p, http.MethodPost, "/v1/chat/completions", body, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token status = %d", rec.Code)
	}
	wrong := map[string]string{"Authorization": "Bearer nope"}
	if rec := doRequest(p, http.MethodPost, "/v1/chat/completions", body, wrong); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token status = %d", rec.Code)
	}
	ok := map[string]string{"Authorization": "Bearer secret-token"}
	if rec := doRequest(p, http.MethodPost, "/v1/chat/completions", body, ok); rec.Code != http.StatusOK {
		t.Fatalf("valid token status = %d, body = %s", rec.Code, rec.Body.String())
	}
}

func TestChatCompletionAllowIP(t *testing.T) {
	p, _ := newTestProxy(t)
	p.UpdateAuth(p.cfg.Key, p.cfg.Token, "10.0.0.0/8")
	body := `{"messages":[{"role":"user","content":"hi"}]}`
	rec := doRequest(p, http.MethodPost, "/v1/chat/completions", body, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "ai_proxy_allow_ip") {
		t.Fatalf("error should mention the config key: %s", rec.Body.String())
	}
}

func TestChatCompletionUpstreamError(t *testing.T) {
	p, up := newTestProxy(t)
	up.status = http.StatusTooManyRequests
	body := `{"messages":[{"role":"user","content":"hi"}]}`
	rec := doRequest(p, http.MethodPost, "/v1/chat/completions", body, nil)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d", rec.Code)
	}
	var errBody openAIErrorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !strings.Contains(errBody.Error.Message, "quota exceeded") {
		t.Fatalf("upstream message lost: %+v", errBody.Error)
	}
	if snap := p.Stats().Snapshot(); snap.Failed != 1 {
		t.Fatalf("failed counter = %+v", snap)
	}
}

func TestModelsEndpoint(t *testing.T) {
	p, up := newTestProxy(t)
	rec := doRequest(p, http.MethodGet, "/v1/models", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Object string            `json:"object"`
		Data   []openAIModelCard `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if body.Object != "list" || len(body.Data) != 1 || body.Data[0].Id != "gemini-2.5-flash" {
		t.Fatalf("unexpected model list: %+v", body)
	}
	// 第二次要命中缓存，不再打上游
	before := up.callCount()
	doRequest(p, http.MethodGet, "/v1/models", "", nil)
	if after := up.callCount(); after != before {
		t.Fatalf("models cache missed: %d -> %d", before, after)
	}
}

func TestPassthroughBeta(t *testing.T) {
	p, up := newTestProxy(t)
	rec := doRequest(p, http.MethodPost, "/v1beta/models/gemini-2.5-flash:generateContent", `{"contents":[]}`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "你好") {
		t.Fatalf("passthrough body not relayed: %s", rec.Body.String())
	}
	if path := up.lastPath(); path != "/v1beta/models/gemini-2.5-flash:generateContent" {
		t.Fatalf("upstream path = %s", path)
	}
	if body := up.lastBody(); body != `{"contents":[]}` {
		t.Fatalf("request body not relayed: %s", body)
	}
}

func TestUnknownEndpoint(t *testing.T) {
	p, _ := newTestProxy(t)
	rec := doRequest(p, http.MethodGet, "/v2/whatever", "", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d", rec.Code)
	}
}

func TestUpstreamURL(t *testing.T) {
	cases := map[string]string{
		"https://generativelanguage.googleapis.com": "https://generativelanguage.googleapis.com/v1beta/models/x",
		"https://proxy.example.com/v1beta":          "https://proxy.example.com/v1beta/models/x",
		"https://proxy.example.com/":                "https://proxy.example.com/v1beta/models/x",
	}
	for base, want := range cases {
		p := New(Config{Upstream: base, Model: defaultModel})
		if got := p.upstreamURL("/models/x"); got != want {
			t.Errorf("upstreamURL(%q) = %q, want %q", base, got, want)
		}
	}
}

// 透传的 SSE 必须做到「上游写一块、客户端立刻读到」。
// httptest.ResponseRecorder 不实现 http.Flusher，测不出这件事，
// 所以这里用真实 server，并让上游刻意在两块之间停顿：
// 一旦有人把逐块刷出改回 io.Copy，客户端就只能等流结束才拿到第一块。
func TestPassthroughStreamNotBuffered(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "data: {\"seq\":0}\n\n")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		time.Sleep(200 * time.Millisecond)
		_, _ = io.WriteString(w, "data: {\"seq\":1}\n\n")
	}))
	defer upstream.Close()

	p := New(Config{
		Upstream:     upstream.URL,
		Key:          "upstream-key",
		Model:        defaultModel,
		Timeout:      5 * time.Second,
		MaxBodyBytes: 1 << 20,
	})
	front := httptest.NewServer(p)
	defer front.Close()

	resp, err := http.Get(front.URL + "/v1beta/models/x:streamGenerateContent?alt=sse")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("content type = %s", ct)
	}

	start := time.Now()
	buf := make([]byte, 64)
	n, err := resp.Body.Read(buf)
	first := time.Since(start)
	if err != nil || n == 0 {
		t.Fatalf("read first chunk: n=%d err=%v", n, err)
	}
	if !strings.Contains(string(buf[:n]), `"seq":0`) {
		t.Fatalf("first chunk = %q", string(buf[:n]))
	}
	if first > 120*time.Millisecond {
		t.Fatalf("first chunk arrived after %v: SSE is buffered", first)
	}

	rest, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read rest: %v", err)
	}
	if !strings.Contains(string(rest), `"seq":1`) {
		t.Fatalf("second chunk lost: %q", string(rest))
	}
}

// 透传路径必须和 OpenAI 路径一样过令牌与来源校验：这条链路能直接消耗上游 key，
// 漏掉校验等于把收费额度挂在公网上。key 与 token 同时存在正是修复前被跳过的组合。
func TestPassthroughRequiresAuth(t *testing.T) {
	p, _ := newTestProxy(t)
	p.UpdateAuth(p.cfg.Key, "secret-token", p.cfg.AllowIP)

	cases := []struct {
		name   string
		header map[string]string
		want   int
	}{
		{"no token", nil, http.StatusUnauthorized},
		{"wrong token", map[string]string{"Authorization": "Bearer nope"}, http.StatusUnauthorized},
		{"valid token", map[string]string{"Authorization": "Bearer secret-token"}, http.StatusOK},
	}
	const path = "/v1beta/models/gemini-2.5-flash:generateContent"
	for _, c := range cases {
		rec := doRequest(p, http.MethodPost, path, `{"contents":[]}`, c.header)
		if rec.Code != c.want {
			t.Fatalf("%s: status = %d, body = %s", c.name, rec.Code, rec.Body.String())
		}
	}

	p.UpdateAuth(p.cfg.Key, p.cfg.Token, "10.0.0.0/8")
	if rec := doRequest(p, http.MethodPost, path, `{"contents":[]}`, cases[2].header); rec.Code != http.StatusForbidden {
		t.Fatalf("allow_ip ignored on passthrough: status = %d", rec.Code)
	}
}

// 没配上游 key 时，客户端用 ?key= 自带 key 也要能通过，
// 这是原生 Gemini 客户端（curl 示例、部分 SDK 版本）的常见写法。
func TestPassthroughQueryKey(t *testing.T) {
	up := newFakeGemini(t)
	cfg := testConfig()
	cfg.Upstream = up.URL
	cfg.Key = ""
	p := New(cfg)
	rec := doRequest(p, http.MethodGet, "/v1beta/models/gemini-2.5-flash?key=client-key", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if q := up.lastQuery(); !strings.Contains(q, "key=client-key") {
		t.Fatalf("query key not relayed: %s", q)
	}
}

// 流式工具轮里上游给的思考签名必须随 tool_call id 发给客户端，
// 客户端回传 id 后签名要原样出现在上游请求的 functionCall part 上。
func TestStreamToolCallCarriesThoughtSignature(t *testing.T) {
	const sig = "CiQB-stream-sig"
	p, up := newTestProxy(t)
	up.stream = []string{
		`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"list_files","args":{"path":"."}},"thoughtSignature":"` + sig + `"}]},"finishReason":"STOP"}]}`,
	}
	body := `{"model":"gemini-2.5-flash","stream":true,"messages":[{"role":"user","content":"列目录"}]}`
	rec := doRequest(p, http.MethodPost, "/v1/chat/completions", body, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	id := ""
	for _, line := range strings.Split(rec.Body.String(), "\n") {
		data := strings.TrimPrefix(strings.TrimSpace(line), "data:")
		if !strings.Contains(data, `"tool_calls"`) {
			continue
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					ToolCalls []struct {
						Id string `json:"id"`
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(data)), &chunk); err != nil {
			continue
		}
		if len(chunk.Choices) > 0 && len(chunk.Choices[0].Delta.ToolCalls) > 0 {
			id = chunk.Choices[0].Delta.ToolCalls[0].Id
		}
	}
	if id == "" {
		t.Fatalf("no tool_call id in stream: %s", rec.Body.String())
	}
	if got := toolCallSignature(id); got != sig {
		t.Fatalf("signature in id = %q, want %q", got, sig)
	}

	// 第二轮：客户端把 id 原样放进 assistant 的 tool_calls，再发工具结果
	round2 := fmt.Sprintf(`{"model":"gemini-2.5-flash","messages":[
		{"role":"user","content":"列目录"},
		{"role":"assistant","tool_calls":[{"id":%q,"type":"function","function":{"name":"list_files","arguments":"{\"path\":\".\"}"}}]},
		{"role":"tool","tool_call_id":%q,"content":"a.txt"}]}`, id, id)
	if rec := doRequest(p, http.MethodPost, "/v1/chat/completions", round2, nil); rec.Code != http.StatusOK {
		t.Fatalf("round2 status = %d, body = %s", rec.Code, rec.Body.String())
	}
	sent := up.lastBody()
	if !strings.Contains(sent, `"thoughtSignature":"`+sig+`"`) {
		t.Fatalf("upstream body lost thoughtSignature: %s", sent)
	}
	// 签名只能落在首个 functionCall 上，其余同轮 part 不能带
	if n := strings.Count(sent, `"thoughtSignature"`); n != 1 {
		t.Fatalf("thoughtSignature appears %d times: %s", n, sent)
	}
}
