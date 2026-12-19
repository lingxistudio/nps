package aiproxy

import (
	"encoding/json"
	"strings"
	"testing"
)

func testConfig() Config {
	return Config{
		Addr:         "127.0.0.1:18099",
		Upstream:     "https://example.invalid",
		Key:          "upstream-key",
		Model:        defaultModel,
		ModelMap:     map[string]string{"my-model": "gemini-2.5-pro"},
		Timeout:      defaultTimeout,
		MaxBodyBytes: defaultMaxBody,
	}
}

func TestResolveModel(t *testing.T) {
	cfg := testConfig()
	cases := map[string]string{
		"gemini-2.5-flash":           "gemini-2.5-flash",
		"models/gemini-2.5-pro":      "gemini-2.5-pro",
		"google/gemini-2.5-flash":    "gemini-2.5-flash",
		"gpt-4o":                     "gemini-2.5-flash",
		"GPT-4":                      "gemini-2.5-pro",
		"my-model":                   "gemini-2.5-pro",
		"totally-unknown-model-name": defaultModel,
		"":                           defaultModel,
	}
	for in, want := range cases {
		if got := cfg.resolveModel(in); got != want {
			t.Errorf("resolveModel(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBuildGeminiRequestSystemAndRoles(t *testing.T) {
	req := &openAIChatRequest{
		Messages: []openAIMessage{
			{Role: "system", Content: rawJSON(`"你是助手"`)},
			{Role: "user", Content: rawJSON(`"第一句"`)},
			{Role: "user", Content: rawJSON(`"第二句"`)},
			{Role: "assistant", Content: rawJSON(`"回答"`)},
		},
	}
	gem, err := buildGeminiRequest(req)
	if err != nil {
		t.Fatalf("buildGeminiRequest: %v", err)
	}
	if gem.SystemInstruction == nil || gem.SystemInstruction.Parts[0].Text != "你是助手" {
		t.Fatalf("system instruction not extracted: %+v", gem.SystemInstruction)
	}
	// 两条连续的 user 消息要合并成一轮，Gemini 不接受同角色连续出现
	if len(gem.Contents) != 2 {
		t.Fatalf("contents = %d, want 2: %+v", len(gem.Contents), gem.Contents)
	}
	if gem.Contents[0].Role != "user" || len(gem.Contents[0].Parts) != 2 {
		t.Fatalf("user turn not merged: %+v", gem.Contents[0])
	}
	if gem.Contents[1].Role != "model" || gem.Contents[1].Parts[0].Text != "回答" {
		t.Fatalf("assistant turn not converted: %+v", gem.Contents[1])
	}
}

func TestBuildGeminiRequestToolRoundTrip(t *testing.T) {
	req := &openAIChatRequest{
		Messages: []openAIMessage{
			{Role: "user", Content: rawJSON(`"北京天气"`)},
			{Role: "assistant", ToolCalls: []openAIToolCall{{
				Id:       "call_1",
				Type:     "function",
				Function: openAIToolCallFuncArg{Name: "get_weather", Arguments: `{"city":"beijing"}`},
			}}},
			{Role: "tool", ToolCallId: "call_1", Content: rawJSON(`"晴 25 度"`)},
		},
	}
	gem, err := buildGeminiRequest(req)
	if err != nil {
		t.Fatalf("buildGeminiRequest: %v", err)
	}
	var call *geminiFuncCall
	var resp *geminiFuncResp
	for _, c := range gem.Contents {
		for _, p := range c.Parts {
			if p.FunctionCall != nil {
				call = p.FunctionCall
			}
			if p.FunctionResponse != nil {
				resp = p.FunctionResponse
			}
		}
	}
	if call == nil || call.Name != "get_weather" || string(call.Args) != `{"city":"beijing"}` {
		t.Fatalf("functionCall not converted: %+v", call)
	}
	// tool 消息只有 tool_call_id，函数名必须从上一轮找回来
	if resp == nil || resp.Name != "get_weather" {
		t.Fatalf("functionResponse name not resolved: %+v", resp)
	}
	if !strings.Contains(string(resp.Response), "晴 25 度") {
		t.Fatalf("functionResponse body = %s", resp.Response)
	}
}

func TestBuildGeminiRequestRejectsBadImage(t *testing.T) {
	req := &openAIChatRequest{Messages: []openAIMessage{{
		Role:    "user",
		Content: rawJSON(`[{"type":"image_url","image_url":{"url":"https://example.com/a.png"}}]`),
	}}}
	if _, err := buildGeminiRequest(req); err == nil {
		t.Fatal("remote image url should be rejected")
	}
}

func TestInlineFromDataURL(t *testing.T) {
	got, err := inlineFromDataURL("data:image/png;base64,iVBORw0KGgo=")
	if err != nil {
		t.Fatalf("inlineFromDataURL: %v", err)
	}
	if got.MimeType != "image/png" || got.Data != "iVBORw0KGgo=" {
		t.Fatalf("unexpected inline data: %+v", got)
	}
	if _, err := inlineFromDataURL("data:image/png;base64,not-base64!!"); err == nil {
		t.Fatal("invalid base64 should be rejected")
	}
}

func TestGenerationConfigAndStop(t *testing.T) {
	temp, max := 0.4, 128
	req := &openAIChatRequest{
		Messages:    []openAIMessage{{Role: "user", Content: rawJSON(`"hi"`)}},
		Temperature: &temp,
		MaxTokens:   &max,
		Stop:        rawJSON(`["END","###"]`),
	}
	gem, err := buildGeminiRequest(req)
	if err != nil {
		t.Fatalf("buildGeminiRequest: %v", err)
	}
	gc := gem.GenerationConfig
	if gc == nil || gc.MaxOutputTokens == nil || *gc.MaxOutputTokens != 128 {
		t.Fatalf("max tokens not mapped: %+v", gc)
	}
	if len(gc.StopSequences) != 2 || gc.StopSequences[0] != "END" {
		t.Fatalf("stop sequences not mapped: %+v", gc.StopSequences)
	}
}

func TestCleanSchemaDropsUnsupportedKeys(t *testing.T) {
	in := rawJSON(`{"type":"object","$schema":"http://json-schema.org/draft-07/schema#","additionalProperties":false,"properties":{"city":{"type":"string"}}}`)
	out := string(cleanSchema(in))
	if strings.Contains(out, "$schema") || strings.Contains(out, "additionalProperties") {
		t.Fatalf("unsupported keys survived: %s", out)
	}
	if !strings.Contains(out, `"city"`) {
		t.Fatalf("properties were dropped: %s", out)
	}
}

func TestGeminiResponseToOpenAI(t *testing.T) {
	var g geminiResponse
	body := `{"candidates":[{"content":{"role":"model","parts":[{"text":"你好"},{"functionCall":{"name":"get_weather","args":{"city":"beijing"}}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":7,"candidatesTokenCount":9,"totalTokenCount":16}}`
	if err := json.Unmarshal([]byte(body), &g); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	out := g.toOpenAI("gemini-2.5-flash", "chatcmpl-test", 1700000000)
	if out.Object != "chat.completion" || len(out.Choices) != 1 {
		t.Fatalf("unexpected response: %+v", out)
	}
	msg := out.Choices[0].Message
	if msg.Content != "你好" || len(msg.ToolCalls) != 1 || msg.ToolCalls[0].Function.Name != "get_weather" {
		t.Fatalf("message not converted: %+v", msg)
	}
	if out.Choices[0].FinishReason == nil || *out.Choices[0].FinishReason != "tool_calls" {
		t.Fatalf("finish reason should be tool_calls: %+v", out.Choices[0].FinishReason)
	}
	if out.Usage.TotalTokens != 16 {
		t.Fatalf("usage = %+v", out.Usage)
	}
}

func TestGeminiFinishMapping(t *testing.T) {
	cases := []struct {
		in   string
		tool bool
		want string
	}{
		{"STOP", false, "stop"},
		{"MAX_TOKENS", false, "length"},
		{"SAFETY", false, "content_filter"},
		{"STOP", true, "tool_calls"},
	}
	for _, c := range cases {
		if got := geminiFinishToOpenAI(c.in, c.tool); got != c.want {
			t.Errorf("geminiFinishToOpenAI(%q,%v) = %q, want %q", c.in, c.tool, got, c.want)
		}
	}
}

func TestParseModelMap(t *testing.T) {
	m := parseModelMap("GPT-4o=gemini-2.5-pro, claude=gemini-2.5-flash;bad")
	if m["gpt-4o"] != "gemini-2.5-pro" || m["claude"] != "gemini-2.5-flash" {
		t.Fatalf("unexpected map: %+v", m)
	}
	if _, ok := m["bad"]; ok {
		t.Fatalf("token without '=' should be ignored: %+v", m)
	}
}

func TestConfigValidate(t *testing.T) {
	cfg := testConfig()
	if err := cfg.validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	// 只配 token 不配上游 key 是合法组合：登录了 Antigravity 账号时上游凭据
	// 来自账号的 OAuth，客户端只要出示这个令牌。这里锁定它仍然能启动。
	tokenOnly := testConfig()
	tokenOnly.Key = ""
	tokenOnly.Token = "abc"
	if err := tokenOnly.validate(); err != nil {
		t.Fatalf("token without upstream key must be accepted: %v", err)
	}
	badUpstream := testConfig()
	badUpstream.Upstream = "example.com"
	if err := badUpstream.validate(); err == nil {
		t.Fatal("upstream without scheme should be rejected")
	}
}

func TestConfigAddress(t *testing.T) {
	if got := (Config{Addr: "8081"}).Address(); got != "0.0.0.0:8081" {
		t.Fatalf("port only = %q", got)
	}
	if got := (Config{Addr: "127.0.0.1:9000"}).Address(); got != "127.0.0.1:9000" {
		t.Fatalf("addr:port = %q", got)
	}
	if got := (Config{}).Address(); got != "" {
		t.Fatalf("empty = %q", got)
	}
}

func TestStatsSnapshot(t *testing.T) {
	s := NewStats(2)
	for i := 0; i < 3; i++ {
		r := s.Begin()
		r.Model = "m"
		r.Prompt, r.Completion = 1, 2
		s.Finish(r, 200, "")
	}
	snap := s.Snapshot()
	if snap.Total != 3 || snap.Prompt != 3 || snap.Completion != 6 {
		t.Fatalf("totals = %+v", snap)
	}
	// 只保留最近 limit 条，且新的在前
	if len(snap.Recent) != 2 {
		t.Fatalf("recent = %d, want 2", len(snap.Recent))
	}
	if snap.Recent[0].Id <= snap.Recent[1].Id {
		t.Fatalf("recent should be newest first: %+v", snap.Recent)
	}
	fail := s.Begin()
	s.Finish(fail, 500, "boom")
	if s.Snapshot().Failed != 1 {
		t.Fatal("failed counter not increased")
	}
}

func rawJSON(s string) json.RawMessage {
	return json.RawMessage(s)
}

// Gemini 3 要求历史里 functionCall part 带着上游给过的 thoughtSignature，
// 丢了就 400。链路是：响应里的签名 → 编进 tool_call id → 客户端回传 id → 还原到 part。
func TestThoughtSignatureSurvivesToolRoundTrip(t *testing.T) {
	const sig = "CiQBcsjK-signature/with+chars=="
	body := `{"candidates":[{"content":{"role":"model","parts":[` +
		`{"functionCall":{"name":"default_api:list_files","args":{"path":"."}},"thoughtSignature":"` + sig + `"}]},` +
		`"finishReason":"STOP"}]}`
	var g geminiResponse
	if err := json.Unmarshal([]byte(body), &g); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	out := g.toOpenAI("gemini-3-pro", "chatcmpl-1", 1700000000)
	if len(out.Choices) != 1 || out.Choices[0].Message == nil || len(out.Choices[0].Message.ToolCalls) != 1 {
		t.Fatalf("tool call not converted: %+v", out.Choices)
	}
	id := out.Choices[0].Message.ToolCalls[0].Id
	if !strings.HasPrefix(id, "call_") {
		t.Fatalf("id = %q", id)
	}
	if got := toolCallSignature(id); got != sig {
		t.Fatalf("signature from id = %q, want %q", got, sig)
	}

	// 客户端按约定把 id 原样回传，转回 Gemini 时签名必须落在同一个 functionCall part 上
	req := &openAIChatRequest{Messages: []openAIMessage{
		{Role: "user", Content: rawJSON(`"列一下目录"`)},
		{Role: "assistant", ToolCalls: []openAIToolCall{{
			Id: id, Type: "function",
			Function: openAIToolCallFuncArg{Name: "default_api:list_files", Arguments: `{"path":"."}`},
		}}},
		{Role: "tool", ToolCallId: id, Content: rawJSON(`"a.txt"`)},
	}}
	gem, err := buildGeminiRequest(req)
	if err != nil {
		t.Fatalf("buildGeminiRequest: %v", err)
	}
	var callPart *geminiPart
	for i := range gem.Contents {
		for j := range gem.Contents[i].Parts {
			if gem.Contents[i].Parts[j].FunctionCall != nil {
				callPart = &gem.Contents[i].Parts[j]
			}
		}
	}
	if callPart == nil {
		t.Fatal("functionCall part missing")
	}
	if callPart.ThoughtSignature != sig {
		t.Fatalf("thoughtSignature = %q, want %q", callPart.ThoughtSignature, sig)
	}
	// 序列化后字段名必须是上游认的 camelCase
	raw, err := json.Marshal(callPart)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(raw), `"thoughtSignature":"`) {
		t.Fatalf("part json = %s", raw)
	}
}

func TestThoughtSignatureOnTextPartMovesToToolCall(t *testing.T) {
	// 模型先输出文本（带签名）再调工具：OpenAI 的文本没地方放签名，得移到工具调用上
	body := `{"candidates":[{"content":{"role":"model","parts":[` +
		`{"text":"我先看看","thoughtSignature":"sig-on-text"},` +
		`{"functionCall":{"name":"ls","args":{}}}]},"finishReason":"STOP"}]}`
	var g geminiResponse
	if err := json.Unmarshal([]byte(body), &g); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	out := g.toOpenAI("gemini-3-pro", "chatcmpl-2", 1700000000)
	msg := out.Choices[0].Message
	if msg.Content != "我先看看" || len(msg.ToolCalls) != 1 {
		t.Fatalf("message = %+v", msg)
	}
	if got := toolCallSignature(msg.ToolCalls[0].Id); got != "sig-on-text" {
		t.Fatalf("signature = %q", got)
	}
}

func TestThoughtPartTextNotShownAsContent(t *testing.T) {
	body := `{"candidates":[{"content":{"role":"model","parts":[` +
		`{"text":"内部思考","thought":true,"thoughtSignature":"sig-thought"},` +
		`{"text":"正文"}]},"finishReason":"STOP"}]}`
	var g geminiResponse
	if err := json.Unmarshal([]byte(body), &g); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if out := g.toOpenAI("gemini-3-pro", "chatcmpl-3", 1700000000); out.Choices[0].Message.Content != "正文" {
		t.Fatalf("content = %q, want 正文", out.Choices[0].Message.Content)
	}
}

func TestMissingSignatureUsesOfficialSentinel(t *testing.T) {
	req := &openAIChatRequest{Messages: []openAIMessage{
		{Role: "user", Content: rawJSON(`"列目录"`)},
		{Role: "assistant", ToolCalls: []openAIToolCall{
			{Id: "call_old", Type: "function", Function: openAIToolCallFuncArg{Name: "a", Arguments: `{}`}},
			{Id: "call_old2", Type: "function", Function: openAIToolCallFuncArg{Name: "b", Arguments: `{}`}},
		}},
		{Role: "tool", ToolCallId: "call_old", Content: rawJSON(`"ok"`)},
	}}
	gem, err := buildGeminiRequest(req)
	if err != nil {
		t.Fatalf("buildGeminiRequest: %v", err)
	}
	var parts []geminiPart
	for _, c := range gem.Contents {
		if c.Role == "model" {
			parts = c.Parts
		}
	}
	if len(parts) != 2 || parts[0].FunctionCall == nil || parts[1].FunctionCall == nil {
		t.Fatalf("model parts = %+v", parts)
	}
	// 旧会话里的 tool_call id 不带签名，必须补官方哨兵，否则整轮被 400 拒掉
	if parts[0].ThoughtSignature != geminiSentinelSignature {
		t.Fatalf("first part signature = %q", parts[0].ThoughtSignature)
	}
	// 其余 functionCall 不能带签名（带了上游也会 400）
	if parts[1].ThoughtSignature != "" || parts[1].ThoughtSignatureSnake != "" {
		t.Fatalf("second part should carry no signature: %+v", parts[1])
	}
}

func TestOnlyFirstFunctionCallKeepsSignature(t *testing.T) {
	sig1, sig2 := "sig-first", "sig-second"
	req := &openAIChatRequest{Messages: []openAIMessage{
		{Role: "user", Content: rawJSON(`"q"`)},
		{Role: "assistant", ToolCalls: []openAIToolCall{
			{Id: newToolCallId(sig1), Type: "function", Function: openAIToolCallFuncArg{Name: "a", Arguments: `{}`}},
			{Id: newToolCallId(sig2), Type: "function", Function: openAIToolCallFuncArg{Name: "b", Arguments: `{}`}},
		}},
		{Role: "tool", ToolCallId: newToolCallId(sig1), Content: rawJSON(`"r"`)},
	}}
	gem, err := buildGeminiRequest(req)
	if err != nil {
		t.Fatalf("buildGeminiRequest: %v", err)
	}
	for _, c := range gem.Contents {
		if c.Role != "model" {
			continue
		}
		if c.Parts[0].ThoughtSignature != sig1 {
			t.Fatalf("first = %q, want %q", c.Parts[0].ThoughtSignature, sig1)
		}
		if c.Parts[1].ThoughtSignature != "" {
			t.Fatalf("second should be unsigned, got %q", c.Parts[1].ThoughtSignature)
		}
	}
}

func TestToolCallIdWithoutSignatureIsPlain(t *testing.T) {
	id := newToolCallId("")
	if !strings.HasPrefix(id, "call_") || strings.Contains(id, toolCallSigMarker) {
		t.Fatalf("id = %q", id)
	}
	if toolCallSignature(id) != "" {
		t.Fatal("plain id should carry no signature")
	}
	// 签名里有 base64 的花字符，编码后 id 必须还是 URL/ASCII 安全
	if got := toolCallSignature(newToolCallId("a+b/c==")); got != "a+b/c==" {
		t.Fatalf("round trip = %q", got)
	}
	// 客户端给的外来 id（不是我们生成的）必须安全返回空，不能 panic
	if toolCallSignature("call_unknown") != "" || toolCallSignature("") != "" {
		t.Fatal("foreign id should yield empty signature")
	}
}
