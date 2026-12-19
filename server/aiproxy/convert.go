package aiproxy

// OpenAI 与 Gemini 两套接口的数据结构与互转。
// 上游走 Gemini 的 generateContent，下游按 OpenAI 的 chat.completions 说话，
// 转换只做「客户端真正会用到」的那部分：文本、图片（data URL）、函数调用。

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ---------- 下游：OpenAI ----------

type openAIChatRequest struct {
	Model               string               `json:"model"`
	Messages            []openAIMessage      `json:"messages"`
	Temperature         *float64             `json:"temperature,omitempty"`
	TopP                *float64             `json:"top_p,omitempty"`
	MaxTokens           *int                 `json:"max_tokens,omitempty"`
	MaxCompletionTokens *int                 `json:"max_completion_tokens,omitempty"`
	Stream              bool                 `json:"stream,omitempty"`
	Stop                json.RawMessage      `json:"stop,omitempty"`
	Tools               []openAITool         `json:"tools,omitempty"`
	ToolChoice          json.RawMessage      `json:"tool_choice,omitempty"`
	StreamOptions       *openAIStreamOptions `json:"stream_options,omitempty"`
	User                string               `json:"user,omitempty"`
}

type openAIStreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type openAIMessage struct {
	Role       string           `json:"role"`
	Content    json.RawMessage  `json:"content,omitempty"`
	Name       string           `json:"name,omitempty"`
	ToolCallId string           `json:"tool_call_id,omitempty"`
	ToolCalls  []openAIToolCall `json:"tool_calls,omitempty"`
}

type openAIContentPart struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	ImageURL *struct {
		URL    string `json:"url"`
		Detail string `json:"detail,omitempty"`
	} `json:"image_url,omitempty"`
}

type openAITool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string          `json:"name"`
		Description string          `json:"description,omitempty"`
		Parameters  json.RawMessage `json:"parameters,omitempty"`
	} `json:"function"`
}

type openAIToolCall struct {
	Id       string                `json:"id"`
	Type     string                `json:"type"`
	Function openAIToolCallFuncArg `json:"function"`
}

type openAIToolCallFuncArg struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type openAIUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

type openAIChatResponse struct {
	Id      string         `json:"id"`
	Object  string         `json:"object"`
	Created int64          `json:"created"`
	Model   string         `json:"model"`
	Choices []openAIChoice `json:"choices"`
	Usage   *openAIUsage   `json:"usage,omitempty"`
}

type openAIChoice struct {
	Index        int        `json:"index"`
	Message      *openAIMsg `json:"message,omitempty"`
	Delta        *openAIMsg `json:"delta,omitempty"`
	FinishReason *string    `json:"finish_reason"`
	LogProbs     *struct{}  `json:"logprobs,omitempty"`
}

type openAIMsg struct {
	Role      string           `json:"role,omitempty"`
	Content   string           `json:"content,omitempty"`
	ToolCalls []openAIToolCall `json:"tool_calls,omitempty"`
}

type openAIErrorBody struct {
	Error openAIErrorDetail `json:"error"`
}

type openAIErrorDetail struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Param   string `json:"param,omitempty"`
	Code    string `json:"code,omitempty"`
}

type openAIModelCard struct {
	Id      string `json:"id"`
	Object  string `json:"object"`
	Created int64  `json:"created"`
	OwnedBy string `json:"owned_by"`
}

// ---------- 上游：Gemini ----------

type geminiRequest struct {
	Contents          []geminiContent   `json:"contents"`
	SystemInstruction *geminiContent    `json:"systemInstruction,omitempty"`
	GenerationConfig  *geminiGenConfig  `json:"generationConfig,omitempty"`
	Tools             []geminiTool      `json:"tools,omitempty"`
	ToolConfig        *geminiToolConfig `json:"toolConfig,omitempty"`
}

type geminiContent struct {
	Role  string       `json:"role,omitempty"`
	Parts []geminiPart `json:"parts"`
}

type geminiPart struct {
	Text             string            `json:"text,omitempty"`
	InlineData       *geminiInlineData `json:"inlineData,omitempty"`
	FunctionCall     *geminiFuncCall   `json:"functionCall,omitempty"`
	FunctionResponse *geminiFuncResp   `json:"functionResponse,omitempty"`
	// ThoughtSignature 是 Gemini 3 的思考签名。上游要求把历史里 functionCall part
	// 的签名原样带回，缺一个就回 400；Thought 为 true 的 part 是思考过程，不能当正文输出。
	ThoughtSignature string `json:"thoughtSignature,omitempty"`
	// 个别上游版本用 snake_case 回这个字段，接住它才能不把签名丢掉
	ThoughtSignatureSnake string `json:"thought_signature,omitempty"`
	Thought               bool   `json:"thought,omitempty"`
}

// signature 取签名，两种字段名都认
func (p geminiPart) signature() string {
	if p.ThoughtSignature != "" {
		return p.ThoughtSignature
	}
	return p.ThoughtSignatureSnake
}

type geminiInlineData struct {
	MimeType string `json:"mimeType"`
	Data     string `json:"data"`
}

type geminiFuncCall struct {
	Name string          `json:"name"`
	Args json.RawMessage `json:"args,omitempty"`
}

type geminiFuncResp struct {
	Name     string          `json:"name"`
	Response json.RawMessage `json:"response"`
}

type geminiGenConfig struct {
	Temperature     *float64 `json:"temperature,omitempty"`
	TopP            *float64 `json:"topP,omitempty"`
	MaxOutputTokens *int     `json:"maxOutputTokens,omitempty"`
	StopSequences   []string `json:"stopSequences,omitempty"`
}

type geminiTool struct {
	FunctionDeclarations []geminiFuncDecl `json:"functionDeclarations"`
}

type geminiFuncDecl struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

type geminiToolConfig struct {
	FunctionCallingConfig geminiCallingConfig `json:"functionCallingConfig"`
}

type geminiCallingConfig struct {
	Mode                 string   `json:"mode"`
	AllowedFunctionNames []string `json:"allowedFunctionNames,omitempty"`
}

type geminiResponse struct {
	Candidates []struct {
		Content      geminiContent `json:"content"`
		FinishReason string        `json:"finishReason"`
	} `json:"candidates"`
	UsageMetadata struct {
		PromptTokenCount        int `json:"promptTokenCount"`
		CandidatesTokenCount    int `json:"candidatesTokenCount"`
		TotalTokenCount         int `json:"totalTokenCount"`
		CachedContentTokenCount int `json:"cachedContentTokenCount"`
	} `json:"usageMetadata"`
	PromptFeedback *struct {
		BlockReason string `json:"blockReason"`
	} `json:"promptFeedback"`
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Status  string `json:"status"`
	} `json:"error"`
}

// buildGeminiRequest 把一次 OpenAI 请求翻译成 Gemini 请求
func buildGeminiRequest(req *openAIChatRequest) (*geminiRequest, error) {
	if len(req.Messages) == 0 {
		return nil, errors.New("messages is required")
	}
	out := &geminiRequest{}
	var system strings.Builder
	// toolCallNames 记住 tool_call_id 到函数名的对应关系：
	// OpenAI 的 tool 消息只带 id，而 Gemini 的 functionResponse 要求函数名
	toolCallNames := make(map[string]string)

	for _, m := range req.Messages {
		role := strings.ToLower(strings.TrimSpace(m.Role))
		switch role {
		case "system", "developer":
			text, _, err := parseContentParts(m.Content)
			if err != nil {
				return nil, err
			}
			if system.Len() > 0 && text != "" {
				system.WriteString("\n\n")
			}
			system.WriteString(text)
		case "user":
			parts, err := buildUserParts(m.Content)
			if err != nil {
				return nil, err
			}
			if len(parts) == 0 {
				continue
			}
			out.append("user", parts...)
		case "assistant":
			parts := make([]geminiPart, 0, 2)
			if text, _, err := parseContentParts(m.Content); err != nil {
				return nil, err
			} else if text != "" {
				parts = append(parts, geminiPart{Text: text})
			}
			// 一轮里的思考签名只认一个，而且只能落在首个 functionCall part 上：
			// 其余 part 必须缺席，否则上游照样 400。
			turnSig := ""
			for _, call := range m.ToolCalls {
				if s := toolCallSignature(call.Id); s != "" {
					turnSig = s
					break
				}
			}
			for i, call := range m.ToolCalls {
				args := json.RawMessage(call.Function.Arguments)
				if len(args) == 0 {
					args = json.RawMessage("{}")
				}
				if !json.Valid(args) {
					args = json.RawMessage("{}")
				}
				toolCallNames[call.Id] = call.Function.Name
				part := geminiPart{FunctionCall: &geminiFuncCall{Name: call.Function.Name, Args: args}}
				if i == 0 {
					// 客户端没带回签名（会话由旧版代理产生、或客户端丢了这个 id）时补官方哨兵，
					// 上游认这个占位值，只是效果可能打点折扣，总好过整轮 400
					if turnSig != "" {
						part.ThoughtSignature = turnSig
					} else {
						part.ThoughtSignature = geminiSentinelSignature
					}
				}
				parts = append(parts, part)
			}
			if len(parts) == 0 {
				continue
			}
			out.append("model", parts...)
		case "tool", "function":
			name := toolCallNames[m.ToolCallId]
			if name == "" {
				name = m.Name
			}
			if name == "" {
				name = "tool"
			}
			text, _, err := parseContentParts(m.Content)
			if err != nil {
				return nil, err
			}
			// Gemini 要求 functionResponse 出现在 user 轮里
			out.append("user", geminiPart{FunctionResponse: &geminiFuncResp{
				Name:     name,
				Response: json.RawMessage(fmt.Sprintf(`{"result":%s}`, jsonString(text))),
			}})
		default:
			// 认不出的角色按 user 处理，宁可多转一句也别整段丢掉
			parts, err := buildUserParts(m.Content)
			if err != nil {
				return nil, err
			}
			if len(parts) > 0 {
				out.append("user", parts...)
			}
		}
	}

	if system.Len() > 0 {
		out.SystemInstruction = &geminiContent{Parts: []geminiPart{{Text: system.String()}}}
	}
	if len(out.Contents) == 0 {
		return nil, errors.New("messages contains no usable content")
	}

	if gc := buildGenConfig(req); gc != nil {
		out.GenerationConfig = gc
	}
	if tools := buildGeminiTools(req.Tools); len(tools) > 0 {
		out.Tools = tools
		if tc := buildToolConfig(req.ToolChoice); tc != nil {
			out.ToolConfig = tc
		}
	}
	return out, nil
}

// append 追加一轮内容。Gemini 期望 user/model 交替出现，
// 连续同角色的消息合并成一轮，否则上游会回 400。
func (g *geminiRequest) append(role string, parts ...geminiPart) {
	if len(parts) == 0 {
		return
	}
	if n := len(g.Contents); n > 0 && g.Contents[n-1].Role == role {
		g.Contents[n-1].Parts = append(g.Contents[n-1].Parts, parts...)
		return
	}
	g.Contents = append(g.Contents, geminiContent{Role: role, Parts: parts})
}

// buildGenConfig 只在客户端真的传了参数时才生成，避免把默认值写死到上游
func buildGenConfig(req *openAIChatRequest) *geminiGenConfig {
	gc := &geminiGenConfig{Temperature: req.Temperature, TopP: req.TopP}
	switch {
	case req.MaxCompletionTokens != nil && *req.MaxCompletionTokens > 0:
		gc.MaxOutputTokens = req.MaxCompletionTokens
	case req.MaxTokens != nil && *req.MaxTokens > 0:
		gc.MaxOutputTokens = req.MaxTokens
	}
	gc.StopSequences = parseStop(req.Stop)
	if gc.Temperature == nil && gc.TopP == nil && gc.MaxOutputTokens == nil && len(gc.StopSequences) == 0 {
		return nil
	}
	return gc
}

// parseStop 兼容 OpenAI 的两种写法：字符串或字符串数组
func parseStop(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var one string
	if err := json.Unmarshal(raw, &one); err == nil {
		if s := strings.TrimSpace(one); s != "" {
			return []string{s}
		}
		return nil
	}
	var many []string
	if err := json.Unmarshal(raw, &many); err == nil {
		out := make([]string, 0, len(many))
		for _, s := range many {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func buildGeminiTools(tools []openAITool) []geminiTool {
	decls := make([]geminiFuncDecl, 0, len(tools))
	for _, t := range tools {
		if t.Type != "" && t.Type != "function" {
			continue
		}
		if t.Function.Name == "" {
			continue
		}
		decls = append(decls, geminiFuncDecl{
			Name:        t.Function.Name,
			Description: t.Function.Description,
			Parameters:  cleanSchema(t.Function.Parameters),
		})
	}
	if len(decls) == 0 {
		return nil
	}
	return []geminiTool{{FunctionDeclarations: decls}}
}

// cleanSchema 去掉 Gemini 不接受的 JSON Schema 关键字。
// 客户端的参数表里常带 $schema / additionalProperties，原样转过去会直接 400。
func cleanSchema(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	var v interface{}
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil
	}
	cleaned := stripSchemaKeys(v)
	b, err := json.Marshal(cleaned)
	if err != nil {
		return nil
	}
	return b
}

func stripSchemaKeys(v interface{}) interface{} {
	switch t := v.(type) {
	case map[string]interface{}:
		for _, k := range []string{"$schema", "additionalProperties", "$id", "$defs", "definitions", "strict"} {
			delete(t, k)
		}
		for k, val := range t {
			t[k] = stripSchemaKeys(val)
		}
		return t
	case []interface{}:
		for i, val := range t {
			t[i] = stripSchemaKeys(val)
		}
		return t
	}
	return v
}

func buildToolConfig(raw json.RawMessage) *geminiToolConfig {
	if len(raw) == 0 {
		return nil
	}
	var mode string
	if err := json.Unmarshal(raw, &mode); err == nil {
		switch strings.ToLower(mode) {
		case "none":
			return &geminiToolConfig{FunctionCallingConfig: geminiCallingConfig{Mode: "NONE"}}
		case "required", "any":
			return &geminiToolConfig{FunctionCallingConfig: geminiCallingConfig{Mode: "ANY"}}
		case "auto":
			return &geminiToolConfig{FunctionCallingConfig: geminiCallingConfig{Mode: "AUTO"}}
		}
		return nil
	}
	var obj struct {
		Type     string `json:"type"`
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil
	}
	cfg := geminiCallingConfig{Mode: "ANY"}
	if obj.Function.Name != "" {
		cfg.AllowedFunctionNames = []string{obj.Function.Name}
	} else if strings.EqualFold(obj.Type, "none") {
		return &geminiToolConfig{FunctionCallingConfig: geminiCallingConfig{Mode: "NONE"}}
	}
	return &geminiToolConfig{FunctionCallingConfig: cfg}
}

// parseContentParts 把 content 折成纯文本，system 消息只走这条路径
func parseContentParts(raw json.RawMessage) (string, []geminiPart, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", nil, nil
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return text, []geminiPart{{Text: text}}, nil
	}
	var parts []openAIContentPart
	if err := json.Unmarshal(raw, &parts); err != nil {
		return "", nil, errors.New("message content must be a string or an array of parts")
	}
	var sb strings.Builder
	out := make([]geminiPart, 0, len(parts))
	for _, p := range parts {
		switch p.Type {
		case "text", "input_text", "":
			if p.Text == "" {
				continue
			}
			sb.WriteString(p.Text)
			out = append(out, geminiPart{Text: p.Text})
		case "image_url", "input_image":
			if p.ImageURL == nil || p.ImageURL.URL == "" {
				continue
			}
			inline, err := inlineFromDataURL(p.ImageURL.URL)
			if err != nil {
				return "", nil, err
			}
			out = append(out, geminiPart{InlineData: inline})
		}
	}
	return sb.String(), out, nil
}

// buildUserParts 保留文本与图片的顺序，图片不丢
func buildUserParts(raw json.RawMessage) ([]geminiPart, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		if text == "" {
			return nil, nil
		}
		return []geminiPart{{Text: text}}, nil
	}
	_, parts, err := parseContentParts(raw)
	return parts, err
}

// inlineFromDataURL 解析 data:image/png;base64,xxxx。
// 只接受 data URL：Gemini 的 inlineData 必须带内联字节，
// 外链图片得先上传到 Files API，那不是一次请求能补齐的事。
func inlineFromDataURL(url string) (*geminiInlineData, error) {
	if !strings.HasPrefix(url, "data:") {
		return nil, errors.New("only data: URLs are supported for image_url, upload the file to Gemini Files API and use the native /v1beta endpoint for remote images")
	}
	rest := url[len("data:"):]
	comma := strings.IndexByte(rest, ',')
	if comma < 0 {
		return nil, errors.New("malformed data URL in image_url")
	}
	meta, payload := rest[:comma], rest[comma+1:]
	if !strings.Contains(meta, ";base64") {
		return nil, errors.New("image_url data URL must be base64 encoded")
	}
	mime := meta
	if i := strings.IndexByte(meta, ';'); i >= 0 {
		mime = meta[:i]
	}
	if mime == "" {
		mime = "image/png"
	}
	if _, err := base64.StdEncoding.DecodeString(payload); err != nil {
		return nil, errors.New("image_url data URL is not valid base64")
	}
	return &geminiInlineData{MimeType: mime, Data: payload}, nil
}

// jsonString 把任意文本编成 JSON 字符串字面量
func jsonString(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		return `""`
	}
	return string(b)
}

// newCompletionId 生成 chatcmpl- 前缀的随机 id，和 OpenAI 的形式保持一致
func newCompletionId() string {
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err != nil {
		return "chatcmpl-fallback"
	}
	return "chatcmpl-" + hex.EncodeToString(buf)
}

// geminiFinishToOpenAI 映射结束原因。客户端只认 stop/length/tool_calls/content_filter，
// 其余（STOP 之外的 SAFETY、RECITATION 等）统一折算成 content_filter。
func geminiFinishToOpenAI(reason string, hasToolCall bool) string {
	switch strings.ToUpper(reason) {
	case "MAX_TOKENS":
		return "length"
	case "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII", "IMAGE_SAFETY":
		return "content_filter"
	case "STOP", "":
		if hasToolCall {
			return "tool_calls"
		}
		return "stop"
	}
	if hasToolCall {
		return "tool_calls"
	}
	return "stop"
}

// toOpenAI 把一次完整的 Gemini 响应翻成 OpenAI 的 chat.completion
func (g *geminiResponse) toOpenAI(model, id string, created int64) *openAIChatResponse {
	resp := &openAIChatResponse{
		Id:      id,
		Object:  "chat.completion",
		Created: created,
		Model:   model,
		Usage: &openAIUsage{
			PromptTokens:     g.UsageMetadata.PromptTokenCount,
			CompletionTokens: g.UsageMetadata.CandidatesTokenCount,
			TotalTokens:      g.UsageMetadata.TotalTokenCount,
		},
	}
	if resp.Usage.TotalTokens == 0 {
		resp.Usage.TotalTokens = resp.Usage.PromptTokens + resp.Usage.CompletionTokens
	}
	msg := &openAIMsg{Role: "assistant"}
	if len(g.Candidates) == 0 {
		reason := "stop"
		if g.PromptFeedback != nil && g.PromptFeedback.BlockReason != "" {
			reason = "content_filter"
			msg.Content = "blocked by upstream: " + g.PromptFeedback.BlockReason
		}
		resp.Choices = []openAIChoice{{Index: 0, Message: msg, FinishReason: &reason}}
		return resp
	}
	cand := g.Candidates[0]
	// 一个工具轮里签名只能挂一个，且必须落在首个 functionCall 上。上游有时把签名
	// 放在文本或思考 part 上（模型先说话或思考、再调工具），OpenAI 的文本没地方放它，
	// 所以整轮只取一个签名，交给本轮第一个 tool_call
	roundSig := turnSignature(cand.Content.Parts)
	var text strings.Builder
	for _, p := range cand.Content.Parts {
		if p.Text != "" && !p.Thought {
			text.WriteString(p.Text)
		}
		if p.FunctionCall != nil {
			args := string(p.FunctionCall.Args)
			if args == "" {
				args = "{}"
			}
			sig := ""
			if len(msg.ToolCalls) == 0 {
				sig = roundSig
			}
			msg.ToolCalls = append(msg.ToolCalls, openAIToolCall{
				Id:   newToolCallId(sig),
				Type: "function",
				Function: openAIToolCallFuncArg{
					Name:      p.FunctionCall.Name,
					Arguments: args,
				},
			})
		}
	}
	msg.Content = text.String()
	reason := geminiFinishToOpenAI(cand.FinishReason, len(msg.ToolCalls) > 0)
	resp.Choices = []openAIChoice{{Index: 0, Message: msg, FinishReason: &reason}}
	return resp
}

func randomHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "0"
	}
	return hex.EncodeToString(buf)
}

// toolCallSigMarker 把 Gemini 的思考签名夹带在 OpenAI 的 tool_call id 里。
// OpenAI 协议没有签名这个字段，而 Gemini 3 要求历史里的 functionCall part 原样
// 带回签名，否则直接 400（missing thought_signature）。客户端的约定是 tool_call_id
// 原样回传，所以签名编进 id 是最稳的载体：不用改客户端，也不怕 nps 重启丢缓存。
const toolCallSigMarker = "_ts_"

// newToolCallId 生成 tool_call id，有签名时一并编进去
func newToolCallId(sig string) string {
	id := "call_" + randomHex(9)
	if sig == "" {
		return id
	}
	return id + toolCallSigMarker + base64.RawURLEncoding.EncodeToString([]byte(sig))
}

// toolCallSignature 从客户端回传的 id 里取回签名，没有或解不开就返回空
func toolCallSignature(id string) string {
	i := strings.Index(id, toolCallSigMarker)
	if i < 0 {
		return ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(id[i+len(toolCallSigMarker):])
	if err != nil {
		return ""
	}
	return string(raw)
}

// geminiSentinelSignature 是 Google 官方的占位签名：历史里确实拿不到签名时填它，
// 上游会跳过验签（效果可能打点折扣），总好过整个请求被 400 拒掉。
const geminiSentinelSignature = "skip_thought_signature_validator"

// turnSignature 取一轮 parts 的签名：优先 functionCall part 自带的那一个，
// 其次才是文本 / 思考 part 上的——官方规范要求签名必须落在函数调用上。
func turnSignature(parts []geminiPart) string {
	for _, p := range parts {
		if p.FunctionCall != nil {
			if s := p.signature(); s != "" {
				return s
			}
		}
	}
	for _, p := range parts {
		if s := p.signature(); s != "" {
			return s
		}
	}
	return ""
}
