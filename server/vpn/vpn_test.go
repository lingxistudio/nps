package vpn

import (
	"strings"
	"testing"
)

func TestLookupUnknownProtocol(t *testing.T) {
	if _, ok := Lookup("openvpn"); ok {
		t.Fatal("openvpn 不在能力表里，应当查不到")
	}
	if p, ok := Lookup(" PPTP "); !ok || p.Name != "pptp" {
		t.Fatalf("名字应当大小写与空格不敏感，得到 %v %v", p.Name, ok)
	}
}

func TestProtocolsReturnsCopy(t *testing.T) {
	got := Protocols()
	if len(got) == 0 {
		t.Fatal("能力表不应为空")
	}
	got[0].Notes[0] = "被调用方改掉了"
	got[0].Ports[0].Port = 9
	again := Protocols()
	if again[0].Notes[0] == "被调用方改掉了" || again[0].Ports[0].Port == 9 {
		t.Fatal("Protocols 返回的应当是副本，改动不应影响包内状态")
	}
}

func TestParsePool(t *testing.T) {
	pool, err := parsePool("192.168.200.0/24")
	if err != nil {
		t.Fatalf("解析地址池失败: %v", err)
	}
	if pool.GW != "192.168.200.1" || pool.From != "192.168.200.2" || pool.To != "192.168.200.254" {
		t.Fatalf("地址池边界不对: %+v", pool)
	}
	if got, _ := parsePool(""); got.CIDR != defaultPool {
		t.Fatalf("空地址池应当回退到默认值，得到 %s", got.CIDR)
	}
	if _, err := parsePool("192.168.200.0/30"); err == nil {
		t.Fatal("/30 只剩两个地址，放不下网关加客户端，应当报错")
	}
	if _, err := parsePool("fd00::/64"); err == nil {
		t.Fatal("IPv6 地址池应当报错")
	}
}

func TestBuildPlanPPTPStaysAtEdge(t *testing.T) {
	plan, err := BuildPlan(Request{
		Protocol:   "pptp",
		PublicHost: "vpn.example.com",
		Users:      []User{{Name: "alice", Password: "s3cret"}},
	})
	if err != nil {
		t.Fatalf("生成计划失败: %v", err)
	}
	if plan.Transport != TransportEdge {
		t.Fatalf("PPTP 应当判定为 edge-only，得到 %s", plan.Transport)
	}
	if len(plan.Tunnels) != 0 {
		t.Fatalf("PPTP 不应给出隧道清单，得到 %+v", plan.Tunnels)
	}
	conf := plan.Files[0].Content
	for _, want := range []string{"[pptp]", "pptp\nauth_mschap_v2", "alice=*s3cret", "gw-ip-address=192.168.100.1"} {
		if !strings.Contains(conf, want) {
			t.Fatalf("配置里缺少 %q:\n%s", want, conf)
		}
	}
	if !hasWarning(plan.Warnings, "GRE") {
		t.Fatalf("应当提示 GRE 无法承载: %v", plan.Warnings)
	}
	if plan.Client.Server != "vpn.example.com" || plan.Client.Kind != "PPTP" {
		t.Fatalf("客户端提示不对: %+v", plan.Client)
	}
}

func TestBuildPlanSSTPUsesTCPTunnel(t *testing.T) {
	plan, err := BuildPlan(Request{
		Protocol: "sstp", PublicHost: "vpn.example.com", Target: "192.168.1.10:443",
		Users: []User{{Name: "alice", Password: "s3cret"}},
	})
	if err != nil {
		t.Fatalf("生成计划失败: %v", err)
	}
	if plan.Transport != TransportTunnel {
		t.Fatalf("SSTP 应当能走隧道，得到 %s", plan.Transport)
	}
	if len(plan.Tunnels) != 1 || plan.Tunnels[0].Mode != "tcp" || plan.Tunnels[0].Port != 443 {
		t.Fatalf("SSTP 隧道清单不对: %+v", plan.Tunnels)
	}
	if plan.Tunnels[0].Target != "192.168.1.10:443" {
		t.Fatalf("隧道 target 不对: %s", plan.Tunnels[0].Target)
	}
	conf := plan.Files[0].Content
	if !strings.Contains(conf, "[sstp]") || !strings.Contains(conf, "ssl-cert=/etc/accel-ppp/sstp.pem") {
		t.Fatalf("SSTP 配置缺少证书项:\n%s", conf)
	}
	if plan.Client.Server != "https://vpn.example.com" {
		t.Fatalf("SSTP 客户端地址应当带 https://，得到 %s", plan.Client.Server)
	}
}

func TestBuildPlanIKEv2MapsBothUDPPorts(t *testing.T) {
	plan, err := BuildPlan(Request{
		Protocol: "ikev2", PublicHost: "vpn.example.com", Target: "192.168.1.10",
		Users: []User{{Name: "alice", Password: "s3cret"}},
	})
	if err != nil {
		t.Fatalf("生成计划失败: %v", err)
	}
	if len(plan.Tunnels) != 2 {
		t.Fatalf("IKEv2 需要 500 与 4500 两条隧道，得到 %+v", plan.Tunnels)
	}
	want := map[string]string{"500": "192.168.1.10:500", "4500": "192.168.1.10:4500"}
	for _, spec := range plan.Tunnels {
		if spec.Mode != "udp" {
			t.Fatalf("IKEv2 隧道应当是 udp: %+v", spec)
		}
		key := strings.Split(spec.Target, ":")[1]
		if want[key] != spec.Target {
			t.Fatalf("端口 %s 的 target 应为 %s，得到 %s", key, want[key], spec.Target)
		}
	}
	conf := plan.Files[0].Content
	for _, want := range []string{"version = 2", "auth = eap-mschapv2", "addrs = 192.168.100.0/24", "eap-alice", "secret = \"s3cret\""} {
		if !strings.Contains(conf, want) {
			t.Fatalf("swanctl 配置缺少 %q:\n%s", want, conf)
		}
	}
	if !hasWarning(plan.Warnings, "4500") {
		t.Fatalf("应当提示 4500 的必要性: %v", plan.Warnings)
	}
}

func TestBuildPlanIPsecRequiresPSK(t *testing.T) {
	if _, err := BuildPlan(Request{Protocol: "ipsec", PublicHost: "vpn.example.com"}); err == nil {
		t.Fatal("IPsec 没给 psk 应当报错")
	}
	plan, err := BuildPlan(Request{
		Protocol: "ipsec", PublicHost: "vpn.example.com", PSK: "topsecret",
		Pool: "10.8.0.0/24",
	})
	if err != nil {
		t.Fatalf("生成计划失败: %v", err)
	}
	if len(plan.Tunnels) != 0 {
		t.Fatalf("原生 ESP 无法走隧道，不应给出隧道清单: %+v", plan.Tunnels)
	}
	conf := plan.Files[0].Content
	for _, want := range []string{"version = 1", "auth = psk", "forceencaps = yes", "secret = \"topsecret\""} {
		if !strings.Contains(conf, want) {
			t.Fatalf("IPsec 配置缺少 %q:\n%s", want, conf)
		}
	}
}

func TestBuildPlanValidatesUsersAndTarget(t *testing.T) {
	if _, err := BuildPlan(Request{Protocol: "sstp", PublicHost: "vpn.example.com"}); err == nil {
		t.Fatal("没有账号时应当报错")
	}
	if _, err := BuildPlan(Request{Protocol: "l2tp", PublicHost: "vpn.example.com",
		Users: []User{{Name: "alice"}}}); err == nil {
		t.Fatal("密码为空的账号应当报错")
	}
	plan, err := BuildPlan(Request{Protocol: "l2tp", PublicHost: "vpn.example.com",
		Users: []User{{Name: "alice", Password: "s3cret"}}})
	if err != nil {
		t.Fatalf("生成计划失败: %v", err)
	}
	if len(plan.Tunnels) != 3 {
		t.Fatalf("L2TP/IPsec 需要 1701、500、4500 三条隧道，得到 %+v", plan.Tunnels)
	}
	if !hasWarning(plan.Warnings, "target") {
		t.Fatalf("没给 target 时应当提示使用占位地址: %v", plan.Warnings)
	}
	if _, err := BuildPlan(Request{Protocol: "sstp", PublicHost: "vpn.example.com",
		Target: "192.168.1.10:", Users: []User{{Name: "alice", Password: "s3cret"}}}); err == nil {
		t.Fatal("host:port 缺端口时应当报错")
	}
}

func TestBuildPlanCertCNDefaultsToPublicHost(t *testing.T) {
	plan, err := BuildPlan(Request{
		Protocol: "ikev2", PublicHost: "vpn.example.com",
		Users: []User{{Name: "alice", Password: "s3cret"}},
	})
	if err != nil {
		t.Fatalf("生成计划失败: %v", err)
	}
	if !strings.Contains(plan.Files[0].Content, "certs = vpn.example.com.pem") {
		t.Fatalf("证书名应当取自 public_host:\n%s", plan.Files[0].Content)
	}
	custom, err := BuildPlan(Request{
		Protocol: "ikev2", PublicHost: "vpn.example.com", CertCN: "vpn.corp.example",
		Users: []User{{Name: "alice", Password: "s3cret"}},
	})
	if err != nil {
		t.Fatalf("生成计划失败: %v", err)
	}
	if !strings.Contains(custom.Files[0].Content, "id = vpn.corp.example") {
		t.Fatalf("指定 cert_cn 时应当优先使用:\n%s", custom.Files[0].Content)
	}
}

func TestAccelConfKeepsLoggingCheap(t *testing.T) {
	plan, err := BuildPlan(Request{
		Protocol: "pptp", PublicHost: "vpn.example.com",
		Users: []User{{Name: "alice", Password: "s3cret"}},
	})
	if err != nil {
		t.Fatalf("生成计划失败: %v", err)
	}
	conf := plan.Files[0].Content
	if !strings.Contains(conf, "verbose=0") {
		t.Fatalf("长期运行应当关掉会话日志:\n%s", conf)
	}
	if strings.Contains(conf, "verbose=1") {
		t.Fatalf("verbose=1 会让连接数上千后的日志开销很明显，不应出现在默认配置里:\n%s", conf)
	}
	if !strings.Contains(conf, "thread-count=") {
		t.Fatalf("缺少 thread-count:\n%s", conf)
	}
	if !hasStep(plan.Steps, "logrotate") {
		t.Fatalf("accel-ppp 的日志需要轮转，steps 里应当给出 logrotate: %v", plan.Steps)
	}
}

func TestSwanctlKeepsTunnelsAlive(t *testing.T) {
	plan, err := BuildPlan(Request{
		Protocol: "ikev2", PublicHost: "vpn.example.com",
		Users: []User{{Name: "alice", Password: "s3cret"}},
	})
	if err != nil {
		t.Fatalf("生成计划失败: %v", err)
	}
	conf := plan.Files[0].Content
	for _, want := range []string{
		"mobike = yes",
		"dpd_delay = 30s",
		"dpd_timeout = 90s",
		"rekey_time = 4h",
		"over_time = 10m",
		"rand_time = 0",
		"unique = replace",
	} {
		if !strings.Contains(conf, want) {
			t.Fatalf("swanctl 缺少长连所需的 %q:\n%s", want, conf)
		}
	}
	if !hasWarning(plan.Warnings, "keepalive") {
		t.Fatalf("走 udp 隧道的协议应当提示 NAT-T keepalive 与空闲回收的关系: %v", plan.Warnings)
	}

	// IKEv1 没有 MOBIKE，不能照抄
	ipsec, err := BuildPlan(Request{
		Protocol: "ipsec", PublicHost: "vpn.example.com", PSK: "topsecret",
	})
	if err != nil {
		t.Fatalf("生成计划失败: %v", err)
	}
	if strings.Contains(ipsec.Files[0].Content, "mobike") {
		t.Fatalf("IKEv1 不支持 MOBIKE，不应写进配置:\n%s", ipsec.Files[0].Content)
	}
}

// hasStep 判断 steps 里是否提到某个关键词
func hasStep(steps []string, keyword string) bool {
	for _, s := range steps {
		if strings.Contains(s, keyword) {
			return true
		}
	}
	return false
}

func hasWarning(list []string, keyword string) bool {
	for _, w := range list {
		if strings.Contains(w, keyword) {
			return true
		}
	}
	return false
}
