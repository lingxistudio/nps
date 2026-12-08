package vpn

import (
	"net"
	"strings"
	"testing"
)

// Windows 对服务端证书有三条硬要求：配置里的 certs 文件名与磁盘上的一致、
// 证书带 serverAuth EKU、客户端连的 IP 写成 DNS 型 SAN（@ 前缀）。
// 任何一条掉了，客户端拿到的都只是「尝试的 VPN 隧道失败」，
// 所以证书生成步骤必须和 swanctl.conf 互相锁死。
func TestIKEv2CertStepsMatchConfigAndWindowsRequirements(t *testing.T) {
	for _, cn := range []string{"156.238.229.201", "vpn.example.com"} {
		plan, err := BuildPlan(Request{
			Protocol: "ikev2", Mode: "direct",
			PublicHost: cn, CertCN: cn,
			Users: []User{{Name: "alice", Password: "secret123"}},
		})
		if err != nil {
			t.Fatalf("生成 ikev2 计划失败: %v", err)
		}
		if len(plan.Files) == 0 {
			t.Fatal("ikev2 必须给出 swanctl.conf")
		}
		conf := plan.Files[0].Content
		wantCert := "certs = " + cn + ".pem"
		if !strings.Contains(conf, wantCert) {
			t.Fatalf("配置里应当是 %q:\n%s", wantCert, conf)
		}
		joined := strings.Join(plan.Steps, "\n")
		if !strings.Contains(joined, "/etc/swanctl/x509/"+cn+".pem") {
			t.Fatalf("证书步骤必须写出与 certs 同名的 /etc/swanctl/x509/%s.pem:\n%s", cn, joined)
		}
		if !strings.Contains(joined, "--flag serverAuth") {
			t.Fatalf("Windows 必查 serverAuth EKU，生成命令里必须带 --flag serverAuth:\n%s", joined)
		}
		if net.ParseIP(cn) != nil {
			if !strings.Contains(joined, "--san @"+cn) {
				t.Fatalf("IP 必须用 @ 前缀写成 DNS 型 SAN（iPAddress 型 Windows 报 13801）:\n%s", joined)
			}
		} else if strings.Contains(joined, "--san @") {
			t.Fatalf("域名不该加 @ 前缀:\n%s", joined)
		}
	}
}

// Debian/Ubuntu 的 strongswan 元包不含 pki 与 EAP 插件，不点名装就必然失败
func TestIKEv2InstallsPkiAndEapPlugins(t *testing.T) {
	plan, err := BuildPlan(Request{
		Protocol: "ikev2", Mode: "direct", PublicHost: "vpn.example.com",
		Users: []User{{Name: "alice", Password: "secret123"}},
	})
	if err != nil {
		t.Fatalf("生成 ikev2 计划失败: %v", err)
	}
	joined := strings.Join(plan.Steps, "\n")
	for _, pkg := range []string{"strongswan-pki", "libcharon-extauth-plugins", "libcharon-extra-plugins"} {
		if !strings.Contains(joined, pkg) {
			t.Fatalf("安装步骤必须点名 %s:\n%s", pkg, joined)
		}
	}
}

// 客户端一栏原来写「Windows 需要 strongSwan/其他客户端」，而 Windows 自带
// IKEv2 客户端；同时 CA 必须导进客户端信任，否则证书不受信任直接断开。
func TestIKEv2ClientUsesNativeClientAndCAImport(t *testing.T) {
	plan, err := BuildPlan(Request{
		Protocol: "ikev2", Mode: "direct", PublicHost: "vpn.example.com",
		Users: []User{{Name: "alice", Password: "secret123"}},
	})
	if err != nil {
		t.Fatalf("生成 ikev2 计划失败: %v", err)
	}
	if strings.Contains(plan.Client.Note, "需要 strongSwan") {
		t.Fatalf("Windows 自带 IKEv2 客户端，不该让用户装第三方客户端: %s", plan.Client.Note)
	}
	joined := strings.Join(plan.Steps, "\n")
	if !strings.Contains(joined, "受信任的根证书颁发机构") {
		t.Fatalf("步骤里必须有把 CA 导进客户端信任的操作:\n%s", joined)
	}
}

// Debian/Ubuntu 官方源里没有 accel-ppp（实测 pool 404 + 用户实机 apt 报
// Unable to locate package），计划不能再教人「apt install accel-ppp」，
// 而要先查源、查不到就按上游 README 编译并装 contrib 的 systemd 单元。
func TestAccelPlansDoNotClaimAptPackage(t *testing.T) {
	for _, proto := range []string{"pptp", "l2tp", "sstp"} {
		plan, err := BuildPlan(Request{
			Protocol: proto, Mode: "direct", PublicHost: "1.2.3.4",
			Users: []User{{Name: "alice", Password: "secret123"}},
		})
		if err != nil {
			t.Fatalf("生成 %s 计划失败: %v", proto, err)
		}
		joined := strings.Join(plan.Steps, "\n")
		if strings.Contains(joined, "apt install accel-ppp") || strings.Contains(joined, "apt-get install -y accel-ppp") {
			t.Fatalf("%s 的步骤还在教 apt install accel-ppp，这个包源里没有:\n%s", proto, joined)
		}
		for _, want := range []string{"apt-cache policy accel-ppp", "cmake --install", "contrib/accel-ppp.service"} {
			if !strings.Contains(joined, want) {
				t.Fatalf("%s 的安装步骤缺少 %q:\n%s", proto, want, joined)
			}
		}
	}
}

func TestSanArg(t *testing.T) {
	if got := sanArg("156.238.229.201"); got != "@156.238.229.201" {
		t.Fatalf("IP 要加 @ 前缀，得到 %q", got)
	}
	if got := sanArg("vpn.example.com"); got != "vpn.example.com" {
		t.Fatalf("域名原样返回，得到 %q", got)
	}
	if got := sanArg(" 10.0.0.1 "); got != "@10.0.0.1" {
		t.Fatalf("先去空白再判断，得到 %q", got)
	}
}
