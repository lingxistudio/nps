package vpn

import (
	"fmt"
	"strings"
)

// swanctlConf 生成 strongSwan 的 swanctl.conf：
// ikev2 走 EAP-MSCHAPv2（账号认证，手机/桌面都能直接用），
// ipsec 走 IKEv1 PSK 且强制 forceencaps，让 ESP 封进 UDP 4500。
//
// 除认证之外还固定写了几项跟「长期在线」直接相关的参数：
//   - mobike：客户端换网（Wi-Fi ↔ 4G）时 SA 跟着源地址迁移，不会整条重连；
//   - dpd：对端消失多久算掉线。太短会在弱网里误判，太长会让死 SA 占着地址池；
//   - rekey_time / over_time / rand_time：把重协商摊开，避免一批客户端同时重协商。
func swanctlConf(p Protocol, pool poolSpec, dns []string, users []User, psk, cn string) string {
	var b strings.Builder
	b.WriteString("# 由 nps 生成：strongSwan swanctl 配置，建议落到 /etc/swanctl/swanctl.conf\n")
	b.WriteString("# 加载：swanctl --load-all；证书放在 /etc/swanctl/x509 与 /etc/swanctl/private\n\n")

	conn := p.Name
	b.WriteString("connections {\n")
	fmt.Fprintf(&b, "  %s {\n", conn)
	if p.Name == "ipsec" {
		b.WriteString("    version = 1\n")
	} else {
		b.WriteString("    version = 2\n")
	}
	b.WriteString("    # 同一账号重复登录时替换旧 SA，而不是并存占着地址池\n")
	b.WriteString("    unique = replace\n")
	if p.Name != "ipsec" {
		b.WriteString("    # 换网（Wi-Fi / 4G 切换）时用 MOBIKE 迁移 SA，客户端不需要重连\n")
		b.WriteString("    mobike = yes\n")
	}
	b.WriteString("    # 对端静默 30s 开始探测，90s 无响应判定掉线\n")
	b.WriteString("    dpd_delay = 30s\n")
	b.WriteString("    dpd_timeout = 90s\n")
	b.WriteString("    # IKE SA 4 小时重协商一次，重协商窗口随机摊开 10 分钟，避免集体重连\n")
	b.WriteString("    rekey_time = 4h\n")
	b.WriteString("    over_time = 10m\n")
	b.WriteString("    rand_time = 0\n")
	if p.Name != "ipsec" {
		b.WriteString("    # IKEv2 用 rekey，不用 reauth（reauth 会短暂断流）\n")
		b.WriteString("    reauth_time = 0\n")
	}
	b.WriteString("    fragmentation = yes\n")
	b.WriteString("    local_addrs = %any\n")
	b.WriteString("    remote_addrs = %any\n")
	b.WriteString("    proposals = aes256-sha256-modp2048\n")
	b.WriteString("    local {\n")
	if p.Name == "ipsec" {
		b.WriteString("      auth = psk\n")
	} else {
		b.WriteString("      auth = pubkey\n")
		fmt.Fprintf(&b, "      certs = %s.pem\n", cn)
		fmt.Fprintf(&b, "      id = %s\n", cn)
	}
	b.WriteString("    }\n")
	b.WriteString("    remote {\n")
	if p.Name == "ipsec" {
		b.WriteString("      auth = psk\n")
	} else {
		b.WriteString("      auth = eap-mschapv2\n")
		b.WriteString("      eap_id = %any\n")
	}
	b.WriteString("    }\n")
	if p.Name == "ipsec" {
		b.WriteString("    forceencaps = yes\n")
	} else {
		b.WriteString("    send_cert = always\n")
		b.WriteString("    pools = pool1\n")
	}
	b.WriteString("    children {\n")
	fmt.Fprintf(&b, "      %s {\n", conn)
	b.WriteString("        local_ts = 0.0.0.0/0\n")
	// 只放通客户端之间互访时，把 0.0.0.0/0 换成池网段，流量就不会被整条隧道吞掉
	b.WriteString("        remote_ts = 0.0.0.0/0\n")
	b.WriteString("        esp_proposals = aes256-sha256-modp2048\n")
	b.WriteString("        dpd_action = clear\n")
	b.WriteString("        # 子 SA（ESP）1 小时重协商，窗口摊开 5 分钟\n")
	b.WriteString("        rekey_time = 1h\n")
	b.WriteString("        over_time = 5m\n")
	b.WriteString("      }\n")
	b.WriteString("    }\n")
	b.WriteString("  }\n")
	b.WriteString("}\n\n")

	if p.Name != "ipsec" {
		b.WriteString("pools {\n")
		b.WriteString("  pool1 {\n")
		fmt.Fprintf(&b, "    addrs = %s\n", pool.CIDR)
		if len(dns) > 0 {
			fmt.Fprintf(&b, "    dns = %s\n", strings.Join(dns, ", "))
		}
		b.WriteString("  }\n")
		b.WriteString("}\n\n")
	}

	b.WriteString("secrets {\n")
	if p.Name == "ipsec" {
		b.WriteString("  ike-psk {\n")
		b.WriteString("    id = %any\n")
		fmt.Fprintf(&b, "    secret = \"%s\"\n", psk)
		b.WriteString("  }\n")
	} else {
		for _, u := range users {
			fmt.Fprintf(&b, "  eap-%s {\n", u.Name)
			fmt.Fprintf(&b, "    id = %s\n", u.Name)
			fmt.Fprintf(&b, "    secret = \"%s\"\n", u.Password)
			b.WriteString("  }\n")
		}
	}
	b.WriteString("}\n")
	return b.String()
}
