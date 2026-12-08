package vpn

import (
	"strings"
	"testing"
)

// 部署时靠 [ip-pool] 推出要 SNAT 的网段。真实配置里的形状是
// gw-ip-address=192.168.100.1 + 一行 192.168.100.2-192.168.100.254。
func TestPoolCIDRFromAccelConf(t *testing.T) {
	conf := "[ip-pool]\ngw-ip-address=192.168.100.1\n192.168.100.2-192.168.100.254\n\n[chap-secrets]\ngw-ip-address=192.168.100.1\n"
	if got := poolCIDR(conf); got != "192.168.100.0/24" {
		t.Fatalf("网段应为 192.168.100.0/24，实际 %q", got)
	}
}

// 池子跨 /24 时不能只取一个 /24 就把另一半漏掉
func TestPoolCIDRSpanningSubnets(t *testing.T) {
	conf := "[ip-pool]\ngw-ip-address=10.8.0.1\n10.8.0.2-10.8.1.254\n"
	if got := poolCIDR(conf); got != "10.8.0.0/23" {
		t.Fatalf("跨网段的池子应算出 /23，实际 %q", got)
	}
}

func TestPoolCIDRMissing(t *testing.T) {
	if got := poolCIDR("[ppp]\nmtu=1400\n"); got != "" {
		t.Fatalf("没有 [ip-pool] 时应返回空，实际 %q", got)
	}
}

// MSS 钳制是「能拨上但打不开网页」的唯一解：ppp0 是 1396，客户端按 1400 发大包。
// 这条断言锁住它，省得以后有人觉得这行多余把它删掉。
func TestVPNNetworkScriptClampsMSS(t *testing.T) {
	files := vpnNetworkFiles("192.168.100.0/24")
	byPath := make(map[string]string, len(files))
	for _, f := range files {
		byPath[f.Path] = f.Content
	}
	script, ok := byPath[vpnNetScriptPath]
	if !ok {
		t.Fatalf("缺少 %s", vpnNetScriptPath)
	}
	for _, want := range []string{
		"TCPMSS --clamp-mss-to-pmtu",
		"iptables -t nat -A POSTROUTING -s 192.168.100.0/24 -j MASQUERADE",
		"sysctl -q -w net.ipv4.ip_forward=1",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("网络脚本缺少 %q:\n%s", want, script)
		}
	}
	if _, ok := byPath[vpnSysctlPath]; !ok {
		t.Fatalf("缺少开机持久化的 %s", vpnSysctlPath)
	}
	unit, ok := byPath[vpnNetUnitPath]
	if !ok {
		t.Fatalf("缺少 %s", vpnNetUnitPath)
	}
	if !strings.Contains(unit, "ExecStart="+vpnNetScriptPath) || !strings.Contains(unit, "WantedBy=multi-user.target") {
		t.Fatalf("单元文件不对:\n%s", unit)
	}
}

// 步骤清单里必须有 network，否则部署时这一步根本没地方显示
func TestDeployStepKeysIncludeNetwork(t *testing.T) {
	found := false
	for _, key := range DeployStepKeys() {
		if key == "network" {
			found = true
		}
	}
	if !found {
		t.Fatal("DeployStepKeys 缺少 network（部署步骤与语言串都靠它）")
	}
}
