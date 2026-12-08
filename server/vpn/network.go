package vpn

// VPN 客户端的网络放行：转发、SNAT、MSS 钳制。
//
// 这三项缺一个的表现都不一样，但都表现为「连不上网」：
//   - 不开 ip_forward：客户端能拨上，报「无 Internet 访问」；
//   - 不做 MASQUERADE：客户端能 ping 通网关，访问公网不通；
//   - 不钳 MSS：网页一直转圈。实机验证过——accel-pppd 建的 ppp0 是 1396 字节，
//     而 Windows 按 1400 发包，1397~1400 的 TLS 包在服务端被静默丢弃，
//     ping 通、握手通，就是收不到响应。
//
// 规则落成一个 oneshot 单元而不是直接 iptables：重启后规则会丢，
// 而用户不该为了这个再去装 iptables-persistent。

import (
	"fmt"
	"net"
	"strings"
)

const (
	vpnNetScriptPath = "/usr/local/bin/nps-vpn-net.sh"
	vpnNetUnitPath   = "/etc/systemd/system/nps-vpn-net.service"
	vpnNetUnitName   = "nps-vpn-net.service"
	vpnSysctlPath    = "/etc/sysctl.d/99-nps-vpn.conf"
)

// vpnNetworkFiles 生成开机自应用的网络规则
func vpnNetworkFiles(cidr string) []ConfigFile {
	return []ConfigFile{
		{Path: vpnSysctlPath, Content: "net.ipv4.ip_forward=1\n"},
		{Path: vpnNetScriptPath, Content: vpnNetScript(cidr)},
		{Path: vpnNetUnitPath, Content: vpnNetUnit()},
	}
}

func vpnNetScript(cidr string) string {
	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	b.WriteString("# 由 nps 生成：VPN 客户端的转发、SNAT 与 MSS 钳制\n")
	b.WriteString("# MSS 钳制不能省：ppp0 的 MTU 是 1396，客户端按 1400 发大包会被静默丢弃，\n")
	b.WriteString("# 表现为能拨上、能 ping 通，但网页一直转圈\n")
	b.WriteString("set -e\n")
	b.WriteString("sysctl -q -w net.ipv4.ip_forward=1\n")
	fmt.Fprintf(&b, "iptables -t nat -C POSTROUTING -s %s -j MASQUERADE 2>/dev/null || \\\n", cidr)
	fmt.Fprintf(&b, "    iptables -t nat -A POSTROUTING -s %s -j MASQUERADE\n", cidr)
	b.WriteString("iptables -t mangle -C FORWARD -p tcp --tcp-flags SYN,RST SYN -j TCPMSS --clamp-mss-to-pmtu 2>/dev/null || \\\n")
	b.WriteString("    iptables -t mangle -A FORWARD -p tcp --tcp-flags SYN,RST SYN -j TCPMSS --clamp-mss-to-pmtu\n")
	b.WriteString("exit 0\n")
	return b.String()
}

func vpnNetUnit() string {
	return "[Unit]\n" +
		"Description=nps VPN forwarding, SNAT and MSS clamp\n" +
		"After=network-online.target\n" +
		"Wants=network-online.target\n\n" +
		"[Service]\n" +
		"Type=oneshot\n" +
		"RemainAfterExit=yes\n" +
		"ExecStart=" + vpnNetScriptPath + "\n\n" +
		"[Install]\n" +
		"WantedBy=multi-user.target\n"
}

// poolCIDRFromFiles 从生成的 accel 配置里推出需要 SNAT 的地址池网段。
// 不直接复用请求里的值：部署拿到的只是一组待落盘文件，
// 而池子可能来自账号页或上次部署留下的配置。
func poolCIDRFromFiles(files []ConfigFile) string {
	for _, f := range files {
		if f.Path != accelConfPath {
			continue
		}
		return poolCIDR(f.Content)
	}
	return ""
}

// poolCIDR 从 [ip-pool] 段取网关与「起始-结束」地址范围，算出覆盖它们的网段。
// 例：gw=192.168.100.1、192.168.100.2-192.168.100.254 → 192.168.100.0/24
func poolCIDR(conf string) string {
	gw, from, to := "", "", ""
	inPool := false
	for _, raw := range strings.Split(conf, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			inPool = strings.EqualFold(strings.Trim(line, "[]"), "ip-pool")
			continue
		}
		if !inPool {
			continue
		}
		if v, ok := strings.CutPrefix(line, "gw-ip-address="); ok {
			gw = strings.TrimSpace(v)
			continue
		}
		// 剩下的就是地址范围行，形如 10.8.0.2-10.8.0.254
		if before, after, ok := strings.Cut(line, "-"); ok {
			if net.ParseIP(before) != nil && net.ParseIP(after) != nil {
				from, to = strings.TrimSpace(before), strings.TrimSpace(after)
			}
		}
	}
	if gw != "" {
		if from == "" {
			from = gw
		}
		if to == "" {
			to = gw
		}
	}
	if from == "" {
		return ""
	}
	return cidrForRange(from, to)
}

// cidrForRange 返回能同时覆盖 from / to 的最小常见前缀网段
func cidrForRange(from, to string) string {
	a, b := net.ParseIP(from).To4(), net.ParseIP(to).To4()
	if a == nil || b == nil {
		return ""
	}
	mask := 32
	for i := 0; i < 32; i++ {
		byteIdx, bitIdx := i/8, uint(7-i%8)
		if (a[byteIdx]>>bitIdx)&1 != (b[byteIdx]>>bitIdx)&1 {
			mask = i
			break
		}
	}
	// 前缀网络地址：把 host 位清零
	network := make(net.IP, 4)
	copy(network, a)
	for i := mask; i < 32; i++ {
		network[i/8] &^= 1 << uint(7-i%8)
	}
	return fmt.Sprintf("%s/%d", network.String(), mask)
}
