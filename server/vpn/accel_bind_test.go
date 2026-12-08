package vpn

import (
	"strings"
	"testing"
)

// 服务端直通时 accel-pppd 必须正好听在中继的转发地址上。不写 bind 的话它会按默认
// 端口去抢 443 并与 nps 撞车；中继把流量转到 10443 时又没有任何进程应答，
// 客户端只能拿到「尝试的 VPN 隧道失败」这种没有信息量的报错。
//
// 但 accel-pppd 的 bind 只认裸地址：源码里先 inet_pton，失败就退回 INADDR_ANY，
// 端口由 port 选项单独决定。曾经写成 bind=127.0.0.1:10443，被静默忽略后
// accel-pppd 仍然去抢 443，整条链路起不来。
func TestAccelConfSplitsBindAndPort(t *testing.T) {
	p := mustLookup(t, "sstp")
	pool := poolSpec{CIDR: "10.8.0.0/24", GW: "10.8.0.1", From: "10.8.0.2", To: "10.8.0.254"}
	cert := certPair{CertFile: "/etc/accel-ppp/sstp.pem", KeyFile: "/etc/accel-ppp/sstp.key"}

	conf := accelConfig(p, pool, []string{"8.8.8.8"}, cert, DefaultTarget(443), "")
	if strings.Contains(conf, "bind=127.0.0.1:") {
		t.Fatalf("bind 不能带端口，accel-pppd 会把它当非法地址退回 INADDR_ANY:\n%s", conf)
	}
	if !strings.Contains(conf, "bind=127.0.0.1\n") {
		t.Fatalf("直通时缺少 bind=127.0.0.1:\n%s", conf)
	}
	if !strings.Contains(conf, "port=10443\n") {
		t.Fatalf("直通时缺少 port=10443（端口必须单独给）:\n%s", conf)
	}

	// 直连时不写 bind / port：由守护进程用协议默认端口
	plain := accelConfig(p, pool, []string{"8.8.8.8"}, cert, "", "")
	if strings.Contains(plain, "bind=") || strings.Contains(plain, "port=") {
		t.Fatalf("bind 为空时不该出现 bind / port 行:\n%s", plain)
	}
}

// SSTP 的真实选项名是 ssl-pemfile / ssl-keyfile（不是 ssl-cert / ssl-key），
// 而且不写 accept=ssl 时 accel-pppd 完全不走 TLS（源码只在 accept 含 ssl 时建 SSL_CTX），
// 客户端拿到的只是一句 HTTP 404。
func TestAccelConfSSTPUsesRealOptionNames(t *testing.T) {
	p := mustLookup(t, "sstp")
	pool := poolSpec{CIDR: "10.8.0.0/24", GW: "10.8.0.1", From: "10.8.0.2", To: "10.8.0.254"}
	cert := certPair{CertFile: "/etc/accel-ppp/sstp.pem", KeyFile: "/etc/accel-ppp/sstp.key"}
	conf := accelConfig(p, pool, nil, cert, "", "")

	for _, want := range []string{"accept=ssl\n", "ssl-pemfile=/etc/accel-ppp/sstp.pem\n", "ssl-keyfile=/etc/accel-ppp/sstp.key\n"} {
		if !strings.Contains(conf, want) {
			t.Fatalf("SSTP 配置缺少 %q:\n%s", strings.TrimSpace(want), conf)
		}
	}
	for _, bad := range []string{"ssl-cert=", "ssl-key="} {
		if strings.Contains(conf, bad) {
			t.Fatalf("SSTP 配置里出现了不存在的选项 %q:\n%s", bad, conf)
		}
	}
}

// [client-ip-range] 是「允许接入的客户端源地址」，不写 accel-pppd 会拒绝所有接入；
// 写成内网段会把公网客户端全部挡掉（IP is out of client-ip-range）。
func TestAccelConfAllowsAnyClientSource(t *testing.T) {
	p := mustLookup(t, "pptp")
	pool := poolSpec{CIDR: "10.8.0.0/24", GW: "10.8.0.1", From: "10.8.0.2", To: "10.8.0.254"}
	conf := accelConfig(p, pool, nil, certPair{}, "", "")

	if !strings.Contains(conf, "[client-ip-range]\n0.0.0.0/0\n") {
		t.Fatalf("缺少放行任意来源的 [client-ip-range]:\n%s", conf)
	}
}

// 账号必须落到独立的 chap-secrets 文件：accel-pppd 的 [chap-secrets] 段只认一个文件路径，
// 把「登录名=*密码」直接写进配置等于没有账号（实机验证过，客户端只会认证失败）。
func TestAccelConfDoesNotInlineAccounts(t *testing.T) {
	p := mustLookup(t, "pptp")
	pool := poolSpec{CIDR: "10.8.0.0/24", GW: "10.8.0.1", From: "10.8.0.2", To: "10.8.0.254"}
	conf := accelConfig(p, pool, nil, certPair{}, "", accelCLIDefaultPassword)

	if strings.Contains(conf, "=*") {
		t.Fatalf("配置里不该内联账号:\n%s", conf)
	}
	if !strings.Contains(conf, "chap-secrets="+accelSecretsPath+"\n") {
		t.Fatalf("[chap-secrets] 段必须指向 %s:\n%s", accelSecretsPath, conf)
	}
	// 后台要靠 [cli] 才能读到会话表：没有这一段，accel-cmd 连不上，
	// 页面上的「在线客户端」永远是 0（实机验证过，比上报脚本可靠）
	if !strings.Contains(conf, "[cli]\ntcp="+accelCLIDefaultAddr+"\n") {
		t.Fatalf("[cli] 段必须监听 %s，否则采集不到在线会话:\n%s", accelCLIDefaultAddr, conf)
	}
	if !strings.Contains(conf, "password="+accelCLIDefaultPassword+"\n") {
		t.Fatalf("[cli] 段缺少 password:\n%s", conf)
	}
	// ip-up / ip-down 这套上报已经证明取不到变量（accel 只给 PEERNAME/CALLING_SID），
	// 不能再生成指向脚本的配置，否则用户会以为上报是通的
	if strings.Contains(conf, "ip-up=") || strings.Contains(conf, "[pppd-compat]") {
		t.Fatalf("不该再生成上报脚本挂载:\n%s", conf)
	}
	if !strings.Contains(conf, "\nchap-secrets\n") {
		t.Fatalf("[modules] 里必须启用 chap-secrets 模块，否则账号文件不会被读:\n%s", conf)
	}
}

func TestAccelSecretsFileFormat(t *testing.T) {
	got := accelSecrets([]User{{Name: "alice", Password: "secret123"}})
	if !strings.Contains(got, "\"alice\" * \"secret123\" *\n") {
		t.Fatalf("账号文件必须是 pppd 格式 \"用户\" * \"密码\" *:\n%s", got)
	}
	if empty := accelSecrets(nil); !strings.Contains(empty, "当前没有账号") {
		t.Fatalf("没有账号时应当给出提示:\n%s", empty)
	}
}

func TestBindForTarget(t *testing.T) {
	cases := map[string]string{
		"127.0.0.1:10443": "127.0.0.1:10443",
		"localhost:10443": "localhost:10443",
		"10.0.0.1:443":    "",
		"vpn.internal":    "",
		"":                "",
	}
	for in, want := range cases {
		if got := bindForTarget(in); got != want {
			t.Errorf("bindForTarget(%q)=%q want %q", in, got, want)
		}
	}
}

// 计划页把目标填成本机回环（也就是让 nps 自己转发）时，生成的配置必须真的把守护进程
// 钉在转发目标上，否则用户照着落盘，SSTP 还是连不上。
func TestBuildPlanSSTPBindsLocalRelay(t *testing.T) {
	plan, err := BuildPlan(Request{
		Protocol:   "sstp",
		PublicHost: "vpn.example.com",
		Target:     "127.0.0.1:10443",
		Users:      []User{{Name: "alice", Password: "pass1234"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var conf string
	for _, f := range plan.Files {
		if f.Path == accelConfPath {
			conf = f.Content
		}
	}
	if conf == "" {
		t.Fatalf("sstp 计划里没有 %s：%+v", accelConfPath, plan.Files)
	}
	if !strings.Contains(conf, "bind=127.0.0.1\n") || !strings.Contains(conf, "port=10443\n") {
		t.Fatalf("中继目标没被拆成 bind/port：\n%s", conf)
	}
	// 账号文件必须一起出现在 files 里，否则用户照做会没有账号可用
	foundSecrets := false
	for _, f := range plan.Files {
		if f.Path == accelSecretsPath && strings.Contains(f.Content, "\"alice\" * \"pass1234\" *") {
			foundSecrets = true
		}
	}
	if !foundSecrets {
		t.Fatalf("计划里缺少账号文件 %s：%+v", accelSecretsPath, plan.Files)
	}
}
