package vpn

// 账号与在线会话。
//
// nps 不跑 VPN 协议栈，所以这里的状态有两个来源：
//   - 账号表由后台维护，生成 accel-pppd / strongSwan 配置时直接取用（多账号）；
//   - 会话表由边界机上的记账脚本上报（见 accounting.go），后台据此显示在线客户端与流量。
//
// 两者都落在 conf/ 下的 json 文件里。会话结束（或长时间没上报）时把它这段流量并进
// 账号的历史总计：重启 nps 后在线列表会清空，但累计流量还留着。

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"ehang.io/nps/lib/common"
	"github.com/astaxie/beego/logs"
)

const (
	accountsFileName = "vpn_accounts.json"
	// sessionIdle 内没有再次上报的会话按已断线处理。记账脚本默认 30 秒报一次，
	// 留 3 分钟余量，避免一次网络抖动就把在线客户端算成离线。
	sessionIdle = 3 * time.Minute
	// minPasswordLen 与 maxPasswordLen 限制账号密码长度：太短的密码在 PPTP/L2TP 上
	// 基本等于没有认证，太长则可能超出 accel-ppp 的字段上限。
	minPasswordLen = 8
	maxPasswordLen = 64
)

// Account 是一个持久化的 VPN 账号。Protocol 为空表示所有协议通用。
// RxBytes / TxBytes 是历史累计流量，单位字节，来自会话结束时的汇总。
type Account struct {
	Id        int    `json:"id"`
	Name      string `json:"name"`
	Password  string `json:"password"`
	Protocol  string `json:"protocol,omitempty"`
	Remark    string `json:"remark,omitempty"`
	Disabled  bool   `json:"disabled,omitempty"`
	CreatedAt int64  `json:"created_at"`
	RxBytes   int64  `json:"rx_bytes"`
	TxBytes   int64  `json:"tx_bytes"`
}

// storeData 是落盘的形状
type storeData struct {
	NextId   int       `json:"next_id"`
	Accounts []Account `json:"accounts"`
}

// Store 是账号表。读写都在同一把锁内，web 与 API 并发调用只会串行落盘。
type Store struct {
	mu       sync.Mutex
	path     string
	nextId   int
	accounts []Account
}

var (
	store     *Store
	storeOnce sync.Once
)

// GetStore 返回进程内唯一的账号表
func GetStore() *Store {
	storeOnce.Do(func() {
		store = NewStore(filepath.Join(common.GetRunPath(), "conf", accountsFileName))
	})
	return store
}

// NewStore 从 path 加载账号表，文件不存在时返回空表
func NewStore(path string) *Store {
	s := &Store{path: path, nextId: 1}
	if err := s.load(); err != nil {
		logs.Warn("[VPN] load accounts from %s failed: %v", path, err)
	}
	return s
}

func (s *Store) load() error {
	raw, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var data storeData
	if err := json.Unmarshal(raw, &data); err != nil {
		return err
	}
	s.accounts = data.Accounts
	s.nextId = data.NextId
	for _, a := range s.accounts {
		if a.Id >= s.nextId {
			s.nextId = a.Id + 1
		}
	}
	if s.nextId <= 0 {
		s.nextId = 1
	}
	return nil
}

// saveLocked 原子落盘：先写临时文件再 rename，避免写到一半掉电留下半个 json
func (s *Store) saveLocked() error {
	if s.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(storeData{NextId: s.nextId, Accounts: s.accounts}, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// List 返回全部账号，按 id 升序
func (s *Store) List() []Account {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Account, len(s.accounts))
	copy(out, s.accounts)
	sort.Slice(out, func(i, j int) bool { return out[i].Id < out[j].Id })
	return out
}

// Users 返回可用于生成配置的账号，protocol 为空则只按启用状态过滤
func (s *Store) Users(protocol string) []User {
	protocol = strings.ToLower(strings.TrimSpace(protocol))
	var out []User
	for _, a := range s.List() {
		if a.Disabled {
			continue
		}
		if a.Protocol != "" && protocol != "" && !strings.EqualFold(a.Protocol, protocol) {
			continue
		}
		out = append(out, User{Name: a.Name, Password: a.Password})
	}
	return out
}

// Add 新增账号。同一协议下账号名唯一，避免生成的 chap-secrets 出现重复行。
func (s *Store) Add(name, password, protocol, remark string) (Account, error) {
	name = strings.TrimSpace(name)
	protocol = strings.ToLower(strings.TrimSpace(protocol))
	if !validAccountName(name) {
		return Account{}, errors.New("账号名只能用字母、数字与 _ . @ -，长度 1-32")
	}
	if err := checkPassword(password); err != nil {
		return Account{}, err
	}
	if protocol != "" {
		if _, ok := Lookup(protocol); !ok {
			return Account{}, fmt.Errorf("不支持的协议 %q，可选：%s", protocol, strings.Join(names(), ", "))
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.accounts {
		if strings.EqualFold(a.Name, name) && strings.EqualFold(a.Protocol, protocol) {
			return Account{}, fmt.Errorf("账号 %s 已经存在", name)
		}
	}
	acc := Account{
		Id:        s.nextId,
		Name:      name,
		Password:  password,
		Protocol:  protocol,
		Remark:    strings.TrimSpace(remark),
		CreatedAt: time.Now().Unix(),
	}
	s.nextId++
	s.accounts = append(s.accounts, acc)
	if err := s.saveLocked(); err != nil {
		return Account{}, err
	}
	return acc, nil
}

// SetPassword 改密码
func (s *Store) SetPassword(id int, password string) error {
	if err := checkPassword(password); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.indexLocked(id)
	if i < 0 {
		return errors.New("账号不存在")
	}
	s.accounts[i].Password = password
	return s.saveLocked()
}

// SetDisabled 启用/停用账号
func (s *Store) SetDisabled(id int, disabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.indexLocked(id)
	if i < 0 {
		return errors.New("账号不存在")
	}
	s.accounts[i].Disabled = disabled
	return s.saveLocked()
}

// Delete 删除账号。已在线会话不受影响，下一次上报仍会显示在列表里。
func (s *Store) Delete(id int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.indexLocked(id)
	if i < 0 {
		return errors.New("账号不存在")
	}
	s.accounts = append(s.accounts[:i], s.accounts[i+1:]...)
	return s.saveLocked()
}

// AddFlow 把一段流量累加到账号的历史总计；账号已被删除时静默忽略
func (s *Store) AddFlow(name string, rx, tx int64) {
	if rx <= 0 && tx <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.accounts {
		if s.accounts[i].Name == name {
			s.accounts[i].RxBytes += rx
			s.accounts[i].TxBytes += tx
			// 累计流量不阻塞页面响应，写失败下一段会话会再补，这里只记日志
			if err := s.saveLocked(); err != nil {
				logs.Warn("[VPN] save account flow failed: %v", err)
			}
			return
		}
	}
}

// Stats 返回账号数、启用数、历史累计上下行
func (s *Store) Stats() (total, enabled int, rx, tx int64) {
	for _, a := range s.List() {
		total++
		if !a.Disabled {
			enabled++
		}
		rx += a.RxBytes
		tx += a.TxBytes
	}
	return
}

func (s *Store) indexLocked(id int) int {
	for i := range s.accounts {
		if s.accounts[i].Id == id {
			return i
		}
	}
	return -1
}

func validAccountName(name string) bool {
	if name == "" || len(name) > 32 {
		return false
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '_' || r == '.' || r == '@' || r == '-':
		default:
			return false
		}
	}
	return true
}

// checkPassword 只放行可打印 ASCII：空格会让 chap-secrets 的一行被拆成两段，
// 非 ASCII 在 PPTP/SSTP 的认证里会因字符集不一致而失败。
func checkPassword(password string) error {
	if len(password) < minPasswordLen || len(password) > maxPasswordLen {
		return fmt.Errorf("密码长度需要在 %d-%d 之间", minPasswordLen, maxPasswordLen)
	}
	for _, r := range password {
		if r <= ' ' || r > '~' {
			return errors.New("密码只能用可打印 ASCII 字符，不能有空格")
		}
	}
	return nil
}

// Session 是一个在线客户端。数据来自边界机上的记账上报，
// nps 不会主动去连 accel-ppp / strongSwan。
type Session struct {
	Key       string `json:"key"`
	Protocol  string `json:"protocol"`
	User      string `json:"user"`
	ClientIP  string `json:"client_ip"`
	VpnIP     string `json:"vpn_ip"`
	StartedAt int64  `json:"started_at"`
	LastSeen  int64  `json:"last_seen"`
	RxBytes   int64  `json:"rx_bytes"`
	TxBytes   int64  `json:"tx_bytes"`
	RxRate    int64  `json:"rx_rate"`
	TxRate    int64  `json:"tx_rate"`

	sampleAt int64
	sampleRx int64
	sampleTx int64
}

// SessionReport 是一条上报。Closed 为 true 表示会话已结束（accel-ppp 的 ip-down），
// 这时会把这段流量并进账号的历史总计并从在线列表里移除。
type SessionReport struct {
	Key      string `json:"key,omitempty"`
	Protocol string `json:"protocol"`
	User     string `json:"user"`
	ClientIP string `json:"client_ip,omitempty"`
	VpnIP    string `json:"vpn_ip,omitempty"`
	RxBytes  int64  `json:"rx_bytes"`
	TxBytes  int64  `json:"tx_bytes"`
	Closed   bool   `json:"closed,omitempty"`
}

// SessionStore 是内存里的在线会话表。会话本来就是短命状态，不落盘。
type SessionStore struct {
	mu       sync.Mutex
	sessions map[string]*Session
	idle     time.Duration
	// accounts 只用于会话结束时累加流量，test 里换成本地账号表，不碰 conf/
	accounts *Store
}

var (
	sessions     *SessionStore
	sessionsOnce sync.Once
)

// GetSessions 返回进程内唯一的在线会话表
func GetSessions() *SessionStore {
	sessionsOnce.Do(func() {
		sessions = NewSessionStore(sessionIdle, GetStore())
	})
	return sessions
}

// SessionIdleWindow 返回会话离线判定时长，页面用它说明「多久没上报算掉线」
func SessionIdleWindow() time.Duration {
	return sessionIdle
}

// NewSessionStore 建一张等待上报的空表，idle 为离线判定时长
func NewSessionStore(idle time.Duration, accounts *Store) *SessionStore {
	if idle <= 0 {
		idle = sessionIdle
	}
	return &SessionStore{sessions: make(map[string]*Session), idle: idle, accounts: accounts}
}

// Report 处理一批上报，返回处理后的在线会话数
func (s *SessionStore) Report(list []SessionReport) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().Unix()
	s.pruneLocked(now)
	for _, rep := range list {
		user := strings.TrimSpace(rep.User)
		if user == "" {
			continue
		}
		key := strings.TrimSpace(rep.Key)
		if key == "" {
			key = strings.ToLower(strings.TrimSpace(rep.Protocol)) + "|" + user + "|" + strings.TrimSpace(rep.ClientIP)
		}
		cur, ok := s.sessions[key]
		if rep.Closed {
			if ok {
				s.foldLocked(cur)
				delete(s.sessions, key)
			}
			continue
		}
		if !ok {
			cur = &Session{
				Key:       key,
				Protocol:  strings.ToLower(strings.TrimSpace(rep.Protocol)),
				User:      user,
				StartedAt: now,
			}
			s.sessions[key] = cur
		}
		if v := strings.TrimSpace(rep.ClientIP); v != "" {
			cur.ClientIP = v
		}
		if v := strings.TrimSpace(rep.VpnIP); v != "" {
			cur.VpnIP = v
		}
		if rep.RxBytes >= cur.RxBytes {
			cur.RxBytes = rep.RxBytes
		}
		if rep.TxBytes >= cur.TxBytes {
			cur.TxBytes = rep.TxBytes
		}
		cur.LastSeen = now
		// 速率用相邻两次上报的差值算：脚本 30 秒报一次，这里就得到 30 秒平均速率，
		// 比按当前字节数猜要稳，也不会因为页面的刷新频率而跳动
		if cur.sampleAt == 0 {
			cur.sampleAt, cur.sampleRx, cur.sampleTx = now, cur.RxBytes, cur.TxBytes
		} else if dt := now - cur.sampleAt; dt >= 1 {
			cur.RxRate = (cur.RxBytes - cur.sampleRx) / dt
			cur.TxRate = (cur.TxBytes - cur.sampleTx) / dt
			cur.sampleAt, cur.sampleRx, cur.sampleTx = now, cur.RxBytes, cur.TxBytes
		}
	}
	return len(s.sessions)
}

// List 返回在线会话，最近上报的排前面
func (s *SessionStore) List() []Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(time.Now().Unix())
	out := make([]Session, 0, len(s.sessions))
	for _, v := range s.sessions {
		out = append(out, *v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].StartedAt != out[j].StartedAt {
			return out[i].StartedAt < out[j].StartedAt
		}
		return out[i].User < out[j].User
	})
	return out
}

// Totals 返回在线数与会话的上行/下行总量
func (s *SessionStore) Totals() (online int, rx, tx int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(time.Now().Unix())
	for _, v := range s.sessions {
		rx += v.RxBytes
		tx += v.TxBytes
	}
	return len(s.sessions), rx, tx
}

// pruneLocked 清掉超时未上报的会话，并把它们的流量并进账号总计。
// LastSeen 是秒级时间戳，因此判定粒度也是秒：idle 给 3 分钟时，最迟 3 分钟零几秒清理。
func (s *SessionStore) pruneLocked(now int64) {
	limit := int64(s.idle / time.Second)
	if limit < 1 {
		limit = 1
	}
	for key, v := range s.sessions {
		if now-v.LastSeen >= limit {
			s.foldLocked(v)
			delete(s.sessions, key)
		}
	}
}

func (s *SessionStore) foldLocked(v *Session) {
	if s.accounts == nil {
		return
	}
	s.accounts.AddFlow(v.User, v.RxBytes, v.TxBytes)
}
