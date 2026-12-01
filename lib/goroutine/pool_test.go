package goroutine

import (
	"sync/atomic"
	"testing"
	"time"
)

type countingCloser struct {
	closed int32
}

func (c *countingCloser) Close() error {
	atomic.AddInt32(&c.closed, 1)
	return nil
}

// 两个方向都还在正常转发时，安静不能当成结束：SSH 会话、WebSocket、
// UDP 隧道映射都会长时间没有报文，误杀会让它们全部断掉。
func TestKeepAliveTailKeepsQuietButActiveConn(t *testing.T) {
	a, b := &countingCloser{}, &countingCloser{}
	var last int64
	var finished int32
	atomic.StoreInt64(&last, time.Now().UnixNano())
	done := make(chan struct{})
	go keepAliveTail(a, b, &last, &finished, done)

	time.Sleep(closeLingerAfterEOF + time.Second)
	close(done)

	if got := atomic.LoadInt32(&a.closed) + atomic.LoadInt32(&b.closed); got != 0 {
		t.Fatalf("两个方向都活跃时不应关闭连接，实际关闭 %d 次", got)
	}
}

// 一端已经结束后，另一方向连续空闲超过 closeLingerAfterEOF 才收工。
func TestKeepAliveTailClosesAfterOneSideFinished(t *testing.T) {
	a, b := &countingCloser{}, &countingCloser{}
	var last int64
	var finished int32 = 1
	atomic.StoreInt64(&last, time.Now().UnixNano())
	done := make(chan struct{})
	defer close(done)
	go keepAliveTail(a, b, &last, &finished, done)

	deadline := time.Now().Add(closeLingerAfterEOF + 3*time.Second)
	for time.Now().Before(deadline) {
		if atomic.LoadInt32(&a.closed) > 0 {
			if atomic.LoadInt32(&b.closed) == 0 {
				t.Fatal("收工时要关闭两端")
			}
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("一端已结束且持续空闲，应当关闭连接")
}
