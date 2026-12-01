package proxy

import (
	"testing"

	"ehang.io/nps/lib/file"
)

// 域名代理端口起不来（配置为空、监听地址不属于本机、或同机 nginx 已经占着 80/443）时，
// Start 必须把错误返回给 AddTask，而不是像原来那样在 goroutine 里 os.Exit(0)：
// 那一退会把 web 管理、已建好的隧道和当前这个测试进程一起带走，所以只要还有 os.Exit
// 这条测试就会直接失败。
func TestHttpStartFailsWhenProxyPortUnavailable(t *testing.T) {
	s := NewHttp(nil, &file.Tunnel{}, 18099, 18098, false, 0, false)
	if err := s.Start(); err == nil {
		t.Fatalf("expected an error when the proxy listeners cannot be started")
	}
}
