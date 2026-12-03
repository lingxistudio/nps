package aiproxy

// 运行期统计：总量、token 用量、最近请求。
// 只放内存，重启即归零——这里关心的是「现在通不通、谁在用」，
// 不做计费，也就没有落盘的必要。

import (
	"sync"
	"sync/atomic"
	"time"
)

// Record 是一条请求记录，字段直接对应管理页表格的列
type Record struct {
	Id         int64
	Time       time.Time
	Client     string
	Endpoint   string
	Model      string
	Stream     bool
	Status     int
	Duration   time.Duration
	Prompt     int
	Completion int
	Err        string
}

// Stats 是所有请求共享的计数器。
// 热路径只用原子操作，最近记录那张表才加锁，避免高频请求互相阻塞。
type Stats struct {
	total      atomic.Int64
	failed     atomic.Int64
	prompt     atomic.Int64
	completion atomic.Int64
	active     atomic.Int64
	started    time.Time

	mu     sync.Mutex
	seq    int64
	recent []Record
	limit  int
}

// NewStats 创建一个统计器，limit 为最近记录条数上限
func NewStats(limit int) *Stats {
	if limit <= 0 {
		limit = recentLimit
	}
	return &Stats{started: time.Now(), limit: limit, recent: make([]Record, 0, limit)}
}

// Started 返回统计起点，管理页据此显示运行时长
func (s *Stats) Started() time.Time {
	if s == nil {
		return time.Time{}
	}
	return s.started
}

// Begin 标记一次请求开始，返回用于结算的句柄
func (s *Stats) Begin() *Record {
	r := &Record{Time: time.Now()}
	if s == nil {
		return r
	}
	s.active.Add(1)
	s.seq++
	r.Id = s.seq
	return r
}

// Finish 结算一次请求：失败计数、token 累加、写入最近记录
func (s *Stats) Finish(r *Record, status int, errMsg string) {
	if r == nil {
		return
	}
	r.Status = status
	r.Err = errMsg
	r.Duration = time.Since(r.Time)
	if s == nil {
		return
	}
	s.active.Add(-1)
	s.total.Add(1)
	if status < 200 || status >= 400 || errMsg != "" {
		s.failed.Add(1)
	}
	s.prompt.Add(int64(r.Prompt))
	s.completion.Add(int64(r.Completion))

	s.mu.Lock()
	defer s.mu.Unlock()
	s.recent = append(s.recent, *r)
	if len(s.recent) > s.limit {
		s.recent = append(s.recent[:0], s.recent[len(s.recent)-s.limit:]...)
	}
}

// Snapshot 是给管理页 / API 的一帧数据
type Snapshot struct {
	Started    time.Time
	Uptime     time.Duration
	Total      int64
	Failed     int64
	Active     int64
	Prompt     int64
	Completion int64
	Recent     []Record
}

// Snapshot 取当前统计，最近记录按时间倒序（新的在前）
func (s *Stats) Snapshot() Snapshot {
	if s == nil {
		return Snapshot{}
	}
	snap := Snapshot{
		Started:    s.started,
		Uptime:     time.Since(s.started),
		Total:      s.total.Load(),
		Failed:     s.failed.Load(),
		Active:     s.active.Load(),
		Prompt:     s.prompt.Load(),
		Completion: s.completion.Load(),
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	snap.Recent = make([]Record, 0, len(s.recent))
	for i := len(s.recent) - 1; i >= 0; i-- {
		snap.Recent = append(snap.Recent, s.recent[i])
	}
	return snap
}

// addTokens 在流式收尾时累加 token：usageMetadata 只在最后一个 chunk 里出现
func (s *Stats) addTokens(r *Record, prompt, completion int) {
	if r == nil {
		return
	}
	if prompt > 0 {
		r.Prompt = prompt
	}
	if completion > 0 {
		r.Completion = completion
	}
}
