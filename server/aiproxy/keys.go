package aiproxy

// 下游 API Key 管理：发给多个人各自的 key，单独停用、单独看调用次数。
// 与 ai_proxy_token 并存 —— 那个是单个共享令牌，这里每个 key 有名字、可单独关闭。
// 上游凭据（Gemini key / 已登录的 Google 账号）不在这里，两件事分开管。

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"ehang.io/nps/lib/common"
	"github.com/astaxie/beego/logs"
)

const (
	keysFileName = "ai_proxy_keys.json"
	// keyMinLen 自定义 key 的最短长度：太短的 key 随便撞得出来
	keyMinLen = 16
	// keySaveEvery 用量统计（次数、最后使用时间）最多这么久落一次盘，
	// 否则每个请求都要写文件
	keySaveEvery = time.Minute
)

// APIKey 是一个下游客户端使用的 key
type APIKey struct {
	Id        string    `json:"id"`
	Name      string    `json:"name"`
	Key       string    `json:"key"`
	Enabled   bool      `json:"enabled"`
	CreatedAt time.Time `json:"created_at"`
	LastUsed  time.Time `json:"last_used,omitempty"`
	Requests  int64     `json:"requests,omitempty"`
}

// APIKeyView 是给页面看的形态，key 只露头尾
type APIKeyView struct {
	Id        string `json:"id"`
	Name      string `json:"name"`
	Masked    string `json:"masked"`
	Enabled   bool   `json:"enabled"`
	CreatedAt string `json:"created_at"`
	LastUsed  string `json:"last_used"`
	Requests  int64  `json:"requests"`
}

// KeyManager 持有 key 表，落盘在 conf/ai_proxy_keys.json
type KeyManager struct {
	mu       sync.Mutex
	path     string
	keys     []*APIKey
	lastSave time.Time
}

var (
	keysMu       sync.RWMutex
	keysInstance *KeyManager
)

// GetKeyManager 返回全局实例，未启动时为 nil
func GetKeyManager() *KeyManager {
	keysMu.RLock()
	defer keysMu.RUnlock()
	return keysInstance
}

func setKeyManager(m *KeyManager) {
	keysMu.Lock()
	keysInstance = m
	keysMu.Unlock()
}

// StartKeysFromConfig 载入 key 表。文件不存在等同于空表，不需要额外开关：
// 没配过就只是一个空列表，页面里也看不到任何生效的 key。
func StartKeysFromConfig() *KeyManager {
	m := NewKeyManager(filepath.Join(common.GetRunPath(), "conf", keysFileName))
	setKeyManager(m)
	if n := m.Count(); n > 0 {
		logs.Info("ai proxy api keys: %d key(s) loaded from %s", n, m.path)
	}
	return m
}

// NewKeyManager 从 path 读 key 表
func NewKeyManager(path string) *KeyManager {
	m := &KeyManager{path: path}
	m.load()
	return m
}

// load 读文件。带 BOM 的 JSON 会被整表丢掉，记事本改过就会这样。
func (m *KeyManager) load() {
	data, err := os.ReadFile(m.path)
	if err != nil {
		return
	}
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	var list []*APIKey
	if err := json.Unmarshal(data, &list); err != nil {
		logs.Warn("ai proxy keys: %s is not readable, starting empty: %v", m.path, err)
		return
	}
	m.keys = list
}

// persist 写回 key 表，权限 0600：文件里是明文 key
func (m *KeyManager) persist() error {
	if err := os.MkdirAll(filepath.Dir(m.path), 0700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(m.keys, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(m.path, raw, 0600)
}

// Count 返回 key 总数
func (m *KeyManager) Count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.keys)
}

// HasEnabled 表示是否有启用的 key，为真时请求必须带任一有效凭据
func (m *KeyManager) HasEnabled() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range m.keys {
		if k.Enabled {
			return true
		}
	}
	return false
}

// List 返回页面展示用的列表
func (m *KeyManager) List() []APIKeyView {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]APIKeyView, 0, len(m.keys))
	for _, k := range m.keys {
		out = append(out, keyView(k))
	}
	return out
}

func keyView(k *APIKey) APIKeyView {
	last := ""
	if !k.LastUsed.IsZero() {
		last = k.LastUsed.Format("2006-01-02 15:04")
	}
	return APIKeyView{
		Id:        k.Id,
		Name:      k.Name,
		Masked:    MaskKey(k.Key),
		Enabled:   k.Enabled,
		CreatedAt: k.CreatedAt.Format("2006-01-02 15:04"),
		LastUsed:  last,
		Requests:  k.Requests,
	}
}

// Add 新建一个 key。key 留空就生成一个随机串；返回的第二个值是明文，
// 页面只在这一刻给出完整 key，之后只能看到头尾。
func (m *KeyManager) Add(name, key string) (APIKeyView, string, error) {
	name = strings.TrimSpace(name)
	key = strings.TrimSpace(key)
	if name == "" {
		return APIKeyView{}, "", errors.New("name is required")
	}
	if len(name) > 64 {
		return APIKeyView{}, "", errors.New("name is too long (max 64)")
	}
	if strings.ContainsAny(name, "\r\n\t<>\"'&") {
		return APIKeyView{}, "", errors.New("name must not contain quotes or line breaks")
	}
	if key == "" {
		key = "sk-" + randomHex(24)
	} else if len(key) < keyMinLen {
		return APIKeyView{}, "", errors.New("key is too short (min 16 chars), leave it empty to generate one")
	}
	if strings.ContainsAny(key, " \t\r\n") {
		return APIKeyView{}, "", errors.New("key must not contain spaces or line breaks")
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range m.keys {
		if k.Name == name {
			return APIKeyView{}, "", errors.New("a key named " + name + " already exists")
		}
		if k.Key == key {
			return APIKeyView{}, "", errors.New("that key is already in the list")
		}
	}
	k := &APIKey{
		Id:        randomHex(4),
		Name:      name,
		Key:       key,
		Enabled:   true,
		CreatedAt: time.Now(),
	}
	m.keys = append(m.keys, k)
	if err := m.persist(); err != nil {
		m.keys = m.keys[:len(m.keys)-1]
		return APIKeyView{}, "", err
	}
	logs.Info("ai proxy keys: added %q", name)
	return keyView(k), key, nil
}

// Remove 删除一个 key
func (m *KeyManager) Remove(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, k := range m.keys {
		if k.Id == id || k.Name == id {
			m.keys = append(m.keys[:i], m.keys[i+1:]...)
			return m.persist()
		}
	}
	return errors.New("api key not found: " + id)
}

// SetEnabled 启用或停用一个 key，停用后立即不能再访问代理
func (m *KeyManager) SetEnabled(id string, on bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range m.keys {
		if k.Id == id || k.Name == id {
			k.Enabled = on
			return m.persist()
		}
	}
	return errors.New("api key not found: " + id)
}

// Verify 判断客户端出示的凭据是不是某个启用的 key。逐个做常量时间比较，
// 不因为长度不同提前返回。
func (m *KeyManager) Verify(presented string) bool {
	if presented == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	ok := false
	for _, k := range m.keys {
		if k.Enabled && subtle.ConstantTimeCompare([]byte(presented), []byte(k.Key)) == 1 {
			ok = true
		}
	}
	return ok
}

// Touch 记录一次使用：次数 +1、更新最后使用时间。
// 落盘按 keySaveEvery 节流，不让每个请求都写文件。
func (m *KeyManager) Touch(presented string) {
	if presented == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range m.keys {
		if subtle.ConstantTimeCompare([]byte(presented), []byte(k.Key)) != 1 {
			continue
		}
		k.Requests++
		k.LastUsed = time.Now()
		if time.Since(m.lastSave) >= keySaveEvery {
			if err := m.persist(); err == nil {
				m.lastSave = time.Now()
			}
		}
		return
	}
}
