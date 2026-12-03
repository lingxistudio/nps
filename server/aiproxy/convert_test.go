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
	// token 与透传 key 共用 Authorization 头，这种组合必须提前拒绝
	bad := testConfig()
	bad.Key = ""
	bad.Token = "abc"
	if err := bad.validate(); err == nil {
		t.Fatal("token without upstream key should be rejected")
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
