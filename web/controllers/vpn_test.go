package controllers

import (
	"strings"
	"testing"

	"ehang.io/nps/server/vpn"
)

// 账号解析要能同时吃 `用户名:密码` 与 `用户名 密码`，空行和 # 注释跳过
func TestParseVpnUsers(t *testing.T) {
	raw := "alice:Pass1234\n\n# 注释行\nbob Pass5678\ncarol\n"
	users := parseVpnUsers(raw)
	if len(users) != 3 {
		t.Fatalf("want 3 users, got %d: %+v", len(users), users)
	}
	cases := []vpn.User{
		{Name: "alice", Password: "Pass1234"},
		{Name: "bob", Password: "Pass5678"},
		{Name: "carol", Password: ""},
	}
	for i, want := range cases {
		if users[i] != want {
			t.Errorf("user %d = %+v, want %+v", i, users[i], want)
		}
	}
}

// 空输入的账号列表交给 BuildPlan 报错，这里不能返回 nil 让调用方 panic
func TestParseVpnUsersEmpty(t *testing.T) {
	if got := parseVpnUsers(" \n\n"); len(got) != 0 {
		t.Fatalf("want empty slice, got %+v", got)
	}
}

// GRE / ESP 没有端口，端口列只显示协议名
func TestPortsText(t *testing.T) {
	got := portsText([]vpn.Port{
		{Proto: "tcp", Port: 1723},
		{Proto: "gre", Port: 0},
	})
	if got != "tcp/1723, GRE" {
		t.Fatalf("got %q", got)
	}
}

// 新建链接必须带上 mode/port/target/client_id，否则跳过去表单是空的、
// 客户端下拉退回第一个，用户点了「新建」却落到别的节点上
func TestTunnelAddURL(t *testing.T) {
	link := tunnelAddURL("/nps", vpn.TunnelSpec{
		Mode:   "udp",
		Port:   4500,
		Target: "10.0.0.5:4500",
		Remark: "IKEv2 NAT-T",
	}, 7)
	for _, want := range []string{"/nps/index/add?", "type=udp", "port=4500", "target=10.0.0.5%3A4500", "client_id=7"} {
		if !strings.Contains(link, want) {
			t.Errorf("link %q missing %q", link, want)
		}
	}
}

// 没有客户端时不能拼出 client_id=0，否则 add 页会预选一个不存在的 ID
func TestTunnelAddURLOmitsZeroClient(t *testing.T) {
	link := tunnelAddURL("", vpn.TunnelSpec{Mode: "tcp", Port: 443}, 0)
	if strings.Contains(link, "client_id") {
		t.Fatalf("link %q should not carry client_id", link)
	}
}

// 协议视图的 Capable 必须与 transport 常量一致，否则页面会把 edge-only 的协议
// 标成「可走隧道」，用户照着映射出一个收不到包的端口
func TestProtocolViewsCapableMatchesTransport(t *testing.T) {
	for _, v := range protocolViews("sstp") {
		want := v.Transport == vpn.TransportTunnel
		if v.Capable != want {
			t.Errorf("%s: capable=%v transport=%s", v.Name, v.Capable, v.Transport)
		}
		if v.Name == "sstp" && !v.Selected {
			t.Error("current protocol must be marked selected")
		}
		if v.Name == "pptp" && v.Selected {
			t.Error("only the current protocol should be selected")
		}
	}
}
