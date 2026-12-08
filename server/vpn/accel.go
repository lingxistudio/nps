package vpn

import (
	"fmt"
	"net"
	"strconv"
	"strings"
)

// accel-pppd 的落盘位置。部署与「一键安装」都按这两个路径走。
const (
	accelConfPath    = "/etc/accel-ppp.conf"
	accelSecretsPath = "/etc/accel-ppp/chap-secrets"
	accelCertPath    = "/etc/accel-ppp/sstp.pem"
	accelKeyPath     = "/etc/accel-ppp/sstp.key"
)

// 导出给 web 层用：一键部署要按路径挑出需要落盘的文件
const (
	AccelConfPath    = accelConfPath
	AccelSecretsPath = accelSecretsPath
)

// certPair 是 SSTP 需要的服务端证书与私钥路径
type certPair struct {
	CertFile string
	KeyFile  string
}

// accelSection 是配置里的一个 ctrl 段（pptp / l2tp / sstp）。
// 一个 accel-pppd 进程可以同时监听多个协议，所以配置里会并列多段；
// 只写当前那一个协议的话，部署 SSTP 会把 PPTP 的段冲掉。
type accelSection struct {
	Name string // pptp / l2tp / sstp
	// Bind 为空表示不写 bind（由协议默认端口兜底）；
	// 形如 "0.0.0.0:1443" 时会拆成 bind + port，accel-pppd 不接受 bind 里带端口
	Bind string
}

// accelDefaultPort 返回各协议不指定端口时的默认监听端口
func accelDefaultPort(name string) int {
	switch name {
	case "pptp":
		return 1723
	case "l2tp":
		return 1701
	case "sstp":
		return 443
	}
	return 0
}

// splitBind 把 "host:port" 拆成 accel-pppd 认识的 bind 与 port。
//
// accel-pppd 的 bind 选项只认裸地址：源码里 sstp.c/pptp.c/l2tp.c 都是先试
// inet_pton，失败就退回 INADDR_ANY，端口单独由 port 选项决定。所以写成
// "127.0.0.1:10443" 会被无声忽略、退回默认端口（SSTP 就是 443）——
// 中继模式下这会让 accel-pppd 去抢 nps 已经占着的 443，直接起不来。
func splitBind(bind string, defPort int) (string, int) {
	bind = strings.TrimSpace(bind)
	if bind == "" {
		return "", defPort
	}
	host, portText, err := net.SplitHostPort(bind)
	if err != nil {
		// 只给了地址：端口用协议默认值
		return bind, defPort
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port <= 0 || port > 65535 {
		return host, defPort
	}
	return host, port
}

// accelConfig 单协议入口，给「只看这一个协议」的调用与测试用
func accelConfig(p Protocol, pool poolSpec, dns []string, cert certPair, bind string, accounting bool) string {
	return accelConfigFor([]accelSection{{Name: p.Name, Bind: bind}}, pool, dns, cert, accounting)
}

// accelConfigFor 生成 accel-pppd 配置（可含多个 ctrl 段）。
//
// 每一项都对应实机验证过的一份可用配置：模块清单里少写 chap-secrets 会认证失败，
// 少写 pppd-compat 会话上报不生效；SSTP 不写 accept=ssl 就压根不走 TLS；
// 证书选项叫 ssl-pemfile / ssl-keyfile（不是 ssl-cert / ssl-key）；
// 缺 [client-ip-range] 时 accel-pppd 会在启动日志里警告并拒绝所有接入。
func accelConfigFor(sections []accelSection, pool poolSpec, dns []string, cert certPair, accounting bool) string {
	var b strings.Builder
	b.WriteString("# 由 nps 生成：accel-pppd 服务端配置，落盘到 " + accelConfPath + "\n")
	b.WriteString("# PPP 的 MTU/MRU 留 1400，给 GRE/UDP/TLS 封装留出余量；改小会让部分客户端协商失败\n\n")

	b.WriteString("[modules]\n")
	b.WriteString("log_file\n")
	seen := make(map[string]bool, len(sections))
	for _, sec := range sections {
		if !seen[sec.Name] {
			b.WriteString(sec.Name + "\n")
			seen[sec.Name] = true
		}
	}
	b.WriteString("auth_mschap_v2\n")
	b.WriteString("auth_chap_md5\n")
	b.WriteString("auth_pap\n")
	b.WriteString("ippool\n")
	// 账号存在独立的 chap-secrets 文件里，模块不启用这个段等于没有账号可用
	b.WriteString("chap-secrets\n")
	b.WriteString("pppd_compat\n")
	b.WriteString("connlimit\n\n")

	b.WriteString("[core]\n")
	b.WriteString("log-error=/var/log/accel-ppp/core.log\n")
	b.WriteString("# thread-count 是 PPP 处理线程数：客户端少的小机器给 2 更省内存，\n")
	b.WriteString("# 并发上千时再往上加（一般不超过 CPU 核数，加多反而抢锁）\n")
	b.WriteString("thread-count=2\n\n")

	b.WriteString("[common]\n")
	b.WriteString("# 同一账号重复拨号时替换旧会话。多设备共用账号需要改成 allow，或给每台设备单独开账号\n")
	b.WriteString("single-session=replace\n\n")

	b.WriteString("[ppp]\n")
	b.WriteString("# verbose 长期置 0：会话日志对排查有用，但连接数上千后写日志的 CPU 与磁盘开销很明显；\n")
	b.WriteString("# 排查问题时临时改成 1，处理完改回来\n")
	b.WriteString("verbose=0\n")
	b.WriteString("min-mtu=1280\n")
	b.WriteString("mtu=1400\n")
	b.WriteString("mru=1400\n")
	b.WriteString("ipv4=require\n")
	b.WriteString("lcp-echo-interval=30\n")
	b.WriteString("lcp-echo-failure=4\n\n")

	// 这个段是「允许接入的客户端源地址范围」，不是分配给客户端的地址池。
	// 写成内网段会把所有公网客户端挡在门外（日志里是 IP is out of client-ip-range），
	// 完全不写则直接拒绝所有接入。真正的地址池在 [ip-pool]。
	b.WriteString("[client-ip-range]\n")
	b.WriteString("0.0.0.0/0\n\n")

	for _, sec := range sections {
		writeAccelCtrl(&b, sec, cert)
	}

	b.WriteString("[dns]\n")
	for i, d := range dns {
		fmt.Fprintf(&b, "dns%d=%s\n", i+1, d)
	}
	b.WriteString("\n")

	b.WriteString("[ip-pool]\n")
	fmt.Fprintf(&b, "gw-ip-address=%s\n", pool.GW)
	fmt.Fprintf(&b, "%s-%s\n\n", pool.From, pool.To)

	// 账号放在 pppd 格式的 chap-secrets 文件里（"用户" * "密码" *）。
	// 早前把账号直接写进这个段是错的：accel-pppd 在这里只认一个文件路径。
	b.WriteString("[chap-secrets]\n")
	fmt.Fprintf(&b, "gw-ip-address=%s\n", pool.GW)
	fmt.Fprintf(&b, "chap-secrets=%s\n\n", accelSecretsPath)

	if accounting {
		// 上报脚本自己会 fork 到后台，这里只挂路径；accel-ppp 等脚本返回才继续建立会话，
		// 脚本里因此不能有阻塞调用
		b.WriteString("[pppd-compat]\n")
		b.WriteString("verbose=0\n")
		fmt.Fprintf(&b, "ip-up=%s\n", upScriptPath)
		fmt.Fprintf(&b, "ip-down=%s\n", downScriptPath)
		b.WriteString("log-file=/var/log/accel-ppp/pppd-compat.log\n\n")
	}

	b.WriteString("[log]\n")
	b.WriteString("log-file=/var/log/accel-ppp/accel-ppp.log\n")
	b.WriteString("log-emerg=/var/log/accel-ppp/emerg.log\n")
	b.WriteString("log-fail-file=/var/log/accel-ppp/auth-fail.log\n")
	b.WriteString("copy=1\n")
	b.WriteString("level=3\n")
	return b.String()
}

// writeAccelCtrl 写一个 ctrl 段。只有 SSTP 需要 TLS 相关选项。
func writeAccelCtrl(b *strings.Builder, sec accelSection, cert certPair) {
	bindAddr, port := splitBind(sec.Bind, accelDefaultPort(sec.Name))
	if port <= 0 {
		port = accelDefaultPort(sec.Name)
	}
	switch sec.Name {
	case "pptp":
		b.WriteString("[pptp]\n")
		b.WriteString("verbose=0\n")
		if bindAddr != "" {
			fmt.Fprintf(b, "bind=%s\n", bindAddr)
			fmt.Fprintf(b, "port=%d\n", port)
		}
		b.WriteString("# GRE 不是 TCP/UDP，客户端在 NAT 后面时映射靠协议 47 单独老化，\n")
		b.WriteString("# 空闲时间偏短会出现「连上能用、放一会儿就断流」，必要时把 NAT 侧超时调大\n\n")
	case "l2tp":
		b.WriteString("[l2tp]\n")
		b.WriteString("verbose=0\n")
		if bindAddr != "" {
			fmt.Fprintf(b, "bind=%s\n", bindAddr)
			fmt.Fprintf(b, "port=%d\n", port)
		}
		b.WriteString("\n")
	case "sstp":
		b.WriteString("[sstp]\n")
		b.WriteString("verbose=0\n")
		// 不写这一行 accel-pppd 完全不走 TLS：源码只在 accept 含 "ssl" 时才建 SSL_CTX，
		// 客户端拿到的是一句 HTTP 404，Windows 只会报「尝试的 VPN 隧道失败」
		b.WriteString("accept=ssl\n")
		if bindAddr != "" {
			fmt.Fprintf(b, "bind=%s\n", bindAddr)
			fmt.Fprintf(b, "port=%d\n", port)
		}
		fmt.Fprintf(b, "ssl-pemfile=%s\n", cert.CertFile)
		fmt.Fprintf(b, "ssl-keyfile=%s\n", cert.KeyFile)
		b.WriteString("timeout=60\n")
		b.WriteString("hello-interval=60\n\n")
	}
}

// accelSecrets 生成 pppd 格式的账号文件：每行「登录名 * 密码 *」。
// 用户名与密码都加引号，这样带空格或特殊字符也不会被解析错。
func accelSecrets(users []User) string {
	var b strings.Builder
	b.WriteString("# 由 nps 生成：pppd 格式账号表（\"登录名\" * \"密码\" *），与服务端 VPN 账号页同步\n")
	if len(users) == 0 {
		b.WriteString("# 当前没有账号：客户端会认证失败，先在「账号管理」里加一个\n")
		return b.String()
	}
	for _, u := range users {
		fmt.Fprintf(&b, "\"%s\" * \"%s\" *\n", u.Name, u.Password)
	}
	return b.String()
}
