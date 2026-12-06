package vpn

import (
	"strings"
	"testing"
)

// 服务端直通时 accel-pppd 必须正好听在中继的转发地址上。不写 bind 的话它会按默认
// 端口去抢 443 并与 nps 撞车；中继把流量转到 10443 时又没有任何进程应答，
// 客户端只能拿到「尝试的 VPN 隧道失败」这种没有信息量的报错。
func TestAccelConfWritesBind(t *testing.T) {
	p := mustLookup(t, "sstp")
	pool := poolSpec{CIDR: "10.8.0.0/24", GW: "10.8.0.1", From: "10.8.0.2", To: "10.8.0.254"}
	cert := certPair{CertFile: "/etc/ssl/sstp.pem", KeyFile: "/etc/ssl/sstp.key"}

	conf := accelConf(p, pool, []string{"8.8.8.8"}, nil, cert, DefaultTarget(443), false)
	if !strings.Contains(conf, "bind=127.0.0.1:10443") {
		t.Fatalf("直通时缺少 bind=127.0.0.1:10443:\n%s", conf)
	}

	// 边界机自建时不写 bind：绑到回环会让那台机器只接受本机连接
	plain := accelConf(p, pool, []string{"8.8.8.8"}, nil, cert, "", false)
	if strings.Contains(plain, "bind=") {
		t.Fatalf("bind 为空时不该出现 bind 行:\n%s", plain)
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

// 计划页把目标填成本机回环（也就是让 nps 自己转发）时，生成的配置必须带上 bind，
// 否则用户照着落盘，SSTP 还是连不上。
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
	found := false
	for _, f := range plan.Files {
		if strings.Contains(f.Content, "bind=127.0.0.1:10443") {
			found = true
		}
	}
	if !found {
		t.Fatalf("sstp 计划里没有 bind：%+v", plan.Files)
	}
}
