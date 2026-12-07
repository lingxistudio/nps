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

// 多端口协议（IKEv2 / L2TP）每个端口一行独立提交。
// 这条是 0.36.2 之前「点启用必报 invalid target」的回归点：
// 那个版本把两行拼进一个 <input>，换行被浏览器吃掉，target 变成
// 127.0.0.1:105004500=127.0.0.1:14500。
func TestParseRelayPortsMultiPort(t *testing.T) {
	ports, err := parseRelayPorts("ikev2",
		[]string{"500", "4500"},
		[]string{"127.0.0.1:10500", "127.0.0.1:14500"}, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(ports) != 2 {
		t.Fatalf("want 2 ports, got %d: %+v", len(ports), ports)
	}
	for i, want := range []vpn.RelayPort{
		{Proto: "udp", Port: 500, Target: "127.0.0.1:10500"},
		{Proto: "udp", Port: 4500, Target: "127.0.0.1:14500"},
	} {
		if ports[i] != want {
			t.Errorf("port %d = %+v, want %+v", i, ports[i], want)
		}
	}
}

// 旧表单那种粘成一串的输入必须给中文的可操作错误，不能拼出非法地址再让底层报英文
func TestParseRelayPortsRejectsGluedTargets(t *testing.T) {
	_, err := parseRelayPorts("ikev2", nil, nil, "500=127.0.0.1:105004500=127.0.0.1:14500")
	if err == nil {
		t.Fatal("glued targets must be rejected")
	}
	if !strings.Contains(err.Error(), "每个端口单独一行") {
		t.Fatalf("error should tell how to fix it: %v", err)
	}
}

// 单端口的旧写法仍然可用，别为了修多端口把兼容性一起砍掉
func TestParseRelayPortsLegacySingle(t *testing.T) {
	ports, err := parseRelayPorts("sstp", nil, nil, "8443=127.0.0.1:18443")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(ports) != 1 || ports[0].Port != 8443 || ports[0].Target != "127.0.0.1:18443" {
		t.Fatalf("got %+v", ports)
	}
}

// 什么都没填就按协议声明的默认端口
func TestParseRelayPortsDefaults(t *testing.T) {
	ports, err := parseRelayPorts("sstp", nil, nil, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(ports) != 1 || ports[0].Port != 443 || ports[0].Target != "127.0.0.1:10443" {
		t.Fatalf("got %+v", ports)
	}
}

// 端口留空但填了目标时，端口用声明的默认值，不能变成 0
func TestParseRelayPortsKeepsDeclaredPort(t *testing.T) {
	ports, err := parseRelayPorts("sstp", []string{""}, []string{"10.0.0.9:443"}, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(ports) != 1 || ports[0].Port != 443 || ports[0].Target != "10.0.0.9:443" {
		t.Fatalf("got %+v", ports)
	}
}

// 填错的目标要指名是哪个端口、该长什么样
func TestParseRelayPortsRejectsBadTarget(t *testing.T) {
	_, err := parseRelayPorts("ikev2", []string{"500"}, []string{"127.0.0.1"}, "")
	if err == nil {
		t.Fatal("bad target must be rejected")
	}
	for _, want := range []string{"500", "127.0.0.1:10500"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q should mention %q", err.Error(), want)
		}
	}
}

// 端口填成字母、以及同一端口填两行，都要当场报错而不是静默丢掉一行
func TestParseRelayPortsRejectsBadAndDuplicatePort(t *testing.T) {
	if _, err := parseRelayPorts("sstp", []string{"abc"}, nil, ""); err == nil {
		t.Fatal("non numeric port must be rejected")
	}
	_, err := parseRelayPorts("ikev2", []string{"500", "500"}, nil, "")
	if err == nil || !strings.Contains(err.Error(), "两次") {
		t.Fatalf("duplicate port must be rejected: %v", err)
	}
}

// 服务端 VPN 页：有表单的行必须给出拓扑下拉，走不了中继的协议还要带上
// 就地警告词条。
//
// 两个方向都锁死：把选项藏掉，用户只会以为页面少了功能；不给警告，
// 用户只能点下启用、吃一个报错才知道 GRE / 固定端口走不了中继
// （info-vpnedge* 那批词条就是为这句准备的）。
func TestServiceRowModeOptions(t *testing.T) {
	c := &VpnController{}
	cases := []struct {
		protocol string
		hasForm  bool
		wantWarn bool
	}{
		{protocol: "sstp", hasForm: true, wantWarn: false}, // 两条路都通
		{protocol: "pptp", hasForm: true, wantWarn: true},  // GRE 没有端口
		{protocol: "l2tp", hasForm: true, wantWarn: true},
		{protocol: "ipsec", hasForm: true, wantWarn: true},
		{protocol: "ikev2", hasForm: true, wantWarn: true},
		{protocol: "socks5", hasForm: false, wantWarn: false}, // 没有服务端监听
	}
	for _, tc := range cases {
		p, ok := vpn.Lookup(tc.protocol)
		if !ok {
			t.Fatalf("%s missing from protocol table", tc.protocol)
		}
		row := c.serviceRow(vpn.RelayService{
			Protocol: tc.protocol,
			Mode:     vpn.ModeDirect,
			Ports:    vpn.DirectPorts(p),
		}, false)

		if got := row.CanRelay || row.CanDirect; got != tc.hasForm {
			t.Errorf("%s: row would show a form=%v, want %v", tc.protocol, got, tc.hasForm)
		}
		// 拓扑下拉必须和「有没有表单」一致，否则模板会渲染出没有提交按钮的下拉框
		if row.HasMode != tc.hasForm {
			t.Errorf("%s: HasMode=%v, want %v", tc.protocol, row.HasMode, tc.hasForm)
		}
		if got := row.RelayWarnKey != ""; got != tc.wantWarn {
			t.Errorf("%s: RelayWarnKey=%q, want warning=%v", tc.protocol, row.RelayWarnKey, tc.wantWarn)
		}
		// 警告词条必须真的存在，否则页面上会原样显示 Missing language string
		if row.RelayWarnKey != "" && !strings.HasPrefix(row.RelayWarnKey, "info-vpnedge") {
			t.Errorf("%s: unexpected warning key %q", tc.protocol, row.RelayWarnKey)
		}
	}
}
