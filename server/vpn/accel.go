package vpn

import (
	"fmt"
	"strings"
)

// certPair 是 SSTP 需要的服务端证书与私钥路径
type certPair struct {
	CertFile string
	KeyFile  string
}

// accelConf 生成 accel-pppd 的配置文本（PPTP / L2TP / SSTP）。
// accel-pppd 负责 PPP 与 MPPE/认证，IPsec 那部分另由 strongSwan 承担，
// 因此这里不会出现任何 IPsec 参数。
// bind 是 accel-pppd 该监听的地址，空串表示让它用协议默认端口。
// 走 nps 服务端直通时必须写成中继的转发目标（127.0.0.1:公网端口+10000）：
// accel-pppd 默认去抢 443，而 443 已经被 nps 占着，中继把流量转到 10443 时
// 那里没有任何进程应答，客户端只看到「尝试的 VPN 隧道失败」这种没信息量的报错。
// accounting 为 true 时把会话上报脚本挂到 [ppp] 段，后台才能看到在线客户端与流量。
func accelConf(p Protocol, pool poolSpec, dns []string, users []User, cert certPair, bind string, accounting bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# 由 nps 生成：%s 服务端配置，建议落到 /etc/accel-ppp.conf\n", p.Title)
	fmt.Fprintf(&b, "# PPP 的 MTU/MRU 留 1400，给 GRE/UDP/TLS 封装留出余量，改小会让部分客户端协商失败\n\n")

	b.WriteString("[modules]\n")
	b.WriteString(p.Name + "\n")
	b.WriteString("auth_mschap_v2\n")
	b.WriteString("auth_chap_md5\n")
	b.WriteString("ippool\n\n")

	b.WriteString("[core]\n")
	b.WriteString("log-error=/var/log/accel-ppp/core.log\n")
	b.WriteString("# thread-count 是 PPP 处理线程数：客户端少的小机器给 2 更省内存，\n")
	b.WriteString("# 并发上千时再往上加（一般不超过 CPU 核数，加多反而抢锁）\n")
	b.WriteString("thread-count=4\n\n")

	b.WriteString("[common]\n")
	b.WriteString("# 同一账号重复拨号时替换旧会话。多设备共用账号需要改成 allow，或给每台设备单独开账号\n")
	b.WriteString("single-session=replace\n\n")

	b.WriteString("[ppp]\n")
	b.WriteString("# verbose 长期置 0：会话日志对排查有用，但连接数上千后写日志的 CPU 与磁盘开销很明显；\n")
	b.WriteString("# 排查问题时临时改成 1，处理完改回来\n")
	b.WriteString("verbose=0\n")
	b.WriteString("mtu=1400\n")
	b.WriteString("mru=1400\n")
	b.WriteString("ipv4=require\n")
	b.WriteString("lcp-echo-interval=30\n")
	b.WriteString("lcp-echo-failure=4\n")
	if accounting {
		// 上报脚本自己会 fork 到后台，这里只挂路径；accel-ppp 等脚本返回才继续建立会话，
		// 脚本里因此不能有阻塞调用
		fmt.Fprintf(&b, "ip-up=%s\n", upScriptPath)
		fmt.Fprintf(&b, "ip-down=%s\n", downScriptPath)
	}
	b.WriteString("\n")

	// 只有「由 nps 中继到本机守护进程」时才写 bind；边界机自建（PPTP / L2TP）
	// 让守护进程用协议默认端口，把它绑到回环上会变成只有本机能连
	writeBind := func() {
		if bind != "" {
			fmt.Fprintf(&b, "bind=%s\n", bind)
		}
	}
	switch p.Name {
	case "pptp":
		b.WriteString("[pptp]\n")
		b.WriteString("verbose=0\n")
		writeBind()
		b.WriteString("ip-pool=pool1\n")
		// GRE 的关键点：客户端侧的 NAT 表不认协议 47，nat-table-aging-time 要足够长，
		// 否则空闲一会儿 GRE 映射就被老化掉，表现为「能连上、过一阵断流」
		b.WriteString("# GRE 不是 TCP/UDP，客户端在 NAT 后面时映射靠协议 47 单独老化，\n")
		b.WriteString("# 空闲时间偏短会出现「连上能用、放一会儿就断流」，必要时把 NAT 侧超时调大\n\n")
	case "l2tp":
		b.WriteString("[l2tp]\n")
		b.WriteString("verbose=0\n")
		writeBind()
		b.WriteString("ip-pool=pool1\n\n")
	case "sstp":
		b.WriteString("[sstp]\n")
		b.WriteString("verbose=0\n")
		writeBind()
		fmt.Fprintf(&b, "ssl-cert=%s\n", cert.CertFile)
		fmt.Fprintf(&b, "ssl-key=%s\n", cert.KeyFile)
		b.WriteString("ip-pool=pool1\n\n")
	}

	b.WriteString("[ip-pool]\n")
	fmt.Fprintf(&b, "gw-ip-address=%s\n", pool.GW)
	fmt.Fprintf(&b, "%s-%s=pool1\n\n", pool.From, pool.To)

	b.WriteString("[dns]\n")
	for i, d := range dns {
		fmt.Fprintf(&b, "dns%d=%s\n", i+1, d)
	}
	b.WriteString("\n")

	// accel-pppd 的 chap-secrets 段：gw-ip-address 之后每行一个账号，
	// 写法是「登录名=*密码」。不同发行版打包的版本略有差异，落盘前对一眼官方 sample。
	b.WriteString("# 账号列表：每行「登录名=*密码」，与本机 accel-ppp 版本不一致时按官方 sample 调整\n")
	b.WriteString("[chap-secrets]\n")
	fmt.Fprintf(&b, "gw-ip-address=%s\n", pool.GW)
	if len(users) == 0 {
		b.WriteString("# 没有账号时该段留空，客户端会认证失败\n")
	}
	for _, u := range users {
		fmt.Fprintf(&b, "%s=*%s\n", u.Name, u.Password)
	}
	return b.String()
}
