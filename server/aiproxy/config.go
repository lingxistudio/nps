package aiproxy

// AI 反向代理的配置。所有取值都来自 nps.conf，ai_proxy_port 为空即整体不启用，
// 这样升级后不会凭空多出一个对公网说话的端口。

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/astaxie/beego"
)

const (
	// defaultUpstream 是 Gemini 官方地址。改成自建中转时只填到域名，
	// 路径部分的 /v1beta 由代码拼接，避免出现 /v1beta/v1beta。
	defaultUpstream = "https://generativelanguage.googleapis.com"
	// defaultModel 是请求里没带 model（或带了个完全不认识的别名）时使用的模型
	defaultModel = "gemini-2.5-flash"
	// defaultTimeout 是非流式请求的整体超时；流式不设总超时，否则长回答会被切断
	defaultTimeout = 120 * time.Second
	// defaultMaxBody 单次请求体上限，防止一个超大 JSON 把内存吃掉
	defaultMaxBody int64 = 4 << 20
	// recentLimit 管理页保留的最近请求条数
	recentLimit = 100
)

// Config 描述一个 aiproxy 实例的完整配置
type Config struct {
	// Addr 是监听地址，空字符串表示不启用
	Addr string
	// Upstream 是上游根地址，例如 https://generativelanguage.googleapis.com
	Upstream string
	// Key 是上游（Gemini）的 API Key
	Key string
	// Token 是访问本代理所需的令牌，空表示不校验
	Token string
	// AllowIP 是来源白名单，空表示不限制；支持 IP / CIDR / 前缀通配
	AllowIP string
	// Model 是默认模型
	Model string
	// ModelMap 是客户端模型名到 Gemini 模型名的映射，键统一小写
	ModelMap map[string]string
	// Timeout 是非流式请求的整体超时
	Timeout time.Duration
	// MaxBodyBytes 是请求体上限
	MaxBodyBytes int64
}

// Enabled 表示是否配置了监听地址
func (c Config) Enabled() bool {
	return strings.TrimSpace(c.Addr) != ""
}

// Address 返回规范化后的监听地址；只写端口时补 0.0.0.0
func (c Config) Address() string {
	addr := strings.TrimSpace(c.Addr)
	if addr == "" {
		return ""
	}
	if _, _, err := net.SplitHostPort(addr); err == nil {
		return addr
	}
	if port, err := strconv.Atoi(addr); err == nil && port > 0 && port < 65536 {
		return "0.0.0.0:" + strconv.Itoa(port)
	}
	return addr
}

// validate 给出能直接照着改的错误信息，而不是笼统的配置错误
func (c Config) validate() error {
	if !c.Enabled() {
		return nil
	}
	addr := c.Address()
	if _, portStr, err := net.SplitHostPort(addr); err != nil {
		return fmt.Errorf("ai_proxy_port=%s is not valid, use a port number like 8081 or addr:port", c.Addr)
	} else if port, err := strconv.Atoi(portStr); err != nil || port <= 0 || port > 65535 {
		return fmt.Errorf("ai_proxy_port=%s has an invalid port", c.Addr)
	}
	if c.Key == "" {
		// 没有上游 key 也能跑：客户端可以在 Authorization 头里自带，
		// 但那时 Token 校验会与透传冲突，启动时就讲清楚。
		if c.Token != "" {
			return fmt.Errorf("ai_proxy_token is set but ai_proxy_key is empty: the client token and the upstream key share the Authorization header, so configure ai_proxy_key as well")
		}
	}
	if !strings.HasPrefix(c.Upstream, "http://") && !strings.HasPrefix(c.Upstream, "https://") {
		return fmt.Errorf("ai_proxy_upstream=%s must start with http:// or https://", c.Upstream)
	}
	return nil
}

// FromAppConfig 从 beego 配置里读出 aiproxy 配置。
// 读配置不报致命错误：值不对时返回 error，由调用方打日志并跳过启动，
// 不能让一个可选的增值功能把 nps 主进程拖住。
func FromAppConfig() (Config, error) {
	cfg := Config{
		Addr:         strings.TrimSpace(beego.AppConfig.DefaultString("ai_proxy_port", "")),
		Upstream:     strings.TrimSpace(beego.AppConfig.DefaultString("ai_proxy_upstream", defaultUpstream)),
		Key:          strings.TrimSpace(beego.AppConfig.DefaultString("ai_proxy_key", "")),
		Token:        strings.TrimSpace(beego.AppConfig.DefaultString("ai_proxy_token", "")),
		AllowIP:      strings.TrimSpace(beego.AppConfig.DefaultString("ai_proxy_allow_ip", "")),
		Model:        strings.TrimSpace(beego.AppConfig.DefaultString("ai_proxy_model", defaultModel)),
		ModelMap:     parseModelMap(beego.AppConfig.DefaultString("ai_proxy_model_map", "")),
		Timeout:      time.Duration(beego.AppConfig.DefaultInt("ai_proxy_timeout", int(defaultTimeout/time.Second))) * time.Second,
		MaxBodyBytes: int64(beego.AppConfig.DefaultInt("ai_proxy_max_body", int(defaultMaxBody>>10))) << 10,
	}
	if cfg.Upstream == "" {
		cfg.Upstream = defaultUpstream
	}
	cfg.Upstream = strings.TrimRight(cfg.Upstream, "/")
	if cfg.Model == "" {
		cfg.Model = defaultModel
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = defaultTimeout
	}
	if cfg.MaxBodyBytes <= 0 {
		cfg.MaxBodyBytes = defaultMaxBody
	}
	if err := cfg.validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// parseModelMap 解析 "gpt-4o=gemini-2.5-pro,claude-3-5-sonnet=gemini-2.5-flash" 这样的映射。
// 分隔符同时接受逗号、分号与空白，键统一转小写，因为客户端大小写并不统一。
func parseModelMap(raw string) map[string]string {
	out := make(map[string]string)
	for _, token := range strings.FieldsFunc(raw, func(r rune) bool {
		switch r {
		case ',', ';', '\n', '\r', '\t', ' ':
			return true
		}
		return false
	}) {
		k, v, ok := strings.Cut(token, "=")
		if !ok {
			continue
		}
		k, v = strings.ToLower(strings.TrimSpace(k)), strings.TrimSpace(v)
		if k == "" || v == "" {
			continue
		}
		out[k] = v
	}
	return out
}

// modelAliases 是内置的别名表：绝大多数客户端写死了 gpt-* 或 claude-*，
// 不给一份默认映射就只有一个「模型不存在」的错误。
var modelAliases = map[string]string{
	"gpt-4o":            "gemini-2.5-flash",
	"gpt-4o-mini":       "gemini-2.5-flash",
	"gpt-4-turbo":       "gemini-2.5-flash",
	"gpt-4":             "gemini-2.5-pro",
	"gpt-4.1":           "gemini-2.5-pro",
	"gpt-4.1-mini":      "gemini-2.5-flash",
	"gpt-3.5-turbo":     "gemini-2.5-flash",
	"o1":                "gemini-2.5-pro",
	"o1-mini":           "gemini-2.5-flash",
	"o3":                "gemini-2.5-pro",
	"o3-mini":           "gemini-2.5-flash",
	"o4-mini":           "gemini-2.5-flash",
	"claude-3-opus":     "gemini-2.5-pro",
	"claude-3-5-sonnet": "gemini-2.5-pro",
	"claude-3-5-haiku":  "gemini-2.5-flash",
	"deepseek-chat":     "gemini-2.5-flash",
	"qwen-plus":         "gemini-2.5-flash",
}

// resolveModel 把客户端传来的模型名换成上游认识的 Gemini 模型名。
// 顺序：显式 gemini-* 原样 > 用户映射 > 内置别名 > 默认模型。
func (c Config) resolveModel(name string) string {
	name = strings.TrimSpace(name)
	name = strings.TrimPrefix(name, "models/")
	// 兼容 OpenRouter 风格的 provider/model
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	lower := strings.ToLower(name)
	if v, ok := c.ModelMap[lower]; ok {
		return v
	}
	if strings.HasPrefix(lower, "gemini-") || strings.HasPrefix(lower, "gemma-") ||
		strings.HasPrefix(lower, "text-embedding-") || strings.HasPrefix(lower, "imagen-") {
		return name
	}
	if v, ok := modelAliases[lower]; ok {
		return v
	}
	if name == "" {
		return c.Model
	}
	// 认不出来的名字直接落到默认模型，而不是把 404 甩给用户：
	// 大部分客户端会把模型名写死在配置里，报错反而没人改得动。
	return c.Model
}
