package controllers

import "testing"

// 新建 / 编辑页要把隧道类型折成侧栏的列表页 key，否则这两页侧栏没有选中项
func TestTunnelMenuName(t *testing.T) {
	cases := map[string]string{
		"tcp":       "tcp",
		"udp":       "udp",
		"httpProxy": "http",
		"http":      "http",
		"socks5":    "socks5",
		"ftp":       "ftp",
		"secret":    "secret",
		"p2p":       "p2p",
		"file":      "file",
		"host":      "host",
		"":          "tcp",
		"unknown":   "tcp",
	}
	for mode, want := range cases {
		if got := tunnelMenuName(mode); got != want {
			t.Errorf("tunnelMenuName(%q) = %q, want %q", mode, got, want)
		}
	}
}
