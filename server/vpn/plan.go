package vpn

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
)

const (
	// DefaultPool / DefaultDNS 是部署表单预填的默认值，多数内网照用即可，不用改
	DefaultPool = "192.168.100.0/24"
	DefaultDNS  = "1.1.1.1,8.8.8.8"
	// certDir 是生成配置里默认的证书路径，和 accel-pppd 的惯例一致
	certDir = "/etc/accel-ppp"
)

// User 是一个 VPN 账号
type User struct {
	Name     string `json:"name"`
	Password string `json:"password"`
}

// Request 是一次部署计划请求。Pool 是分给客户端的地址池，PublicHost 是客户端要连的公网地址。
// ReportURL / ReportKey 用于生成会话上报脚本，留空则写占位值。
// Mode 是拓扑：relay=守护进程在另一台机器上，由 nps 转公网端口；direct=守护进程与 nps 同机，
// 自己占公网端口（不需要额外的边界机）。留空按 relay 处理，兼容老调用方。
type Request struct {
	Protocol   string `json:"protocol"`
	Mode       string `json:"mode"`
	PublicHost string `json:"public_host"`
	Target     string `json:"target"`
	Pool       string `json:"pool"`
	DNS        string `json:"dns"`
	PSK        string `json:"psk"`
	ListenPort int    `json:"listen_port"`
	// ExtraProtocols 是同一台机器上其它已启用的 accel 协议（pptp/l2tp/sstp），
	// 它们要出现在同一份配置里，否则部署一个协议会把另一个的段冲掉
	ExtraProtocols []string `json:"extra_protocols"`
	CertCN         string   `json:"cert_cn"`
	Users          []User   `json:"users"`
	ReportURL      string   `json:"report_url"`
	ReportKey      string   `json:"report_key"`
}

// TunnelSpec 是一条需要在 nps 上新建的隧道映射
type TunnelSpec struct {
	Mode   string `json:"mode"`
	Port   int    `json:"port"`
	Target string `json:"target"`
	Remark string `json:"remark"`
}

// ConfigFile 是一个可以直接落盘的配置文件，Path 只是建议位置
type ConfigFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// ClientHint 是给客户端填写用的连接参数
type ClientHint struct {
	Server   string   `json:"server"`
	Kind     string   `json:"kind"`
	Accounts []string `json:"accounts,omitempty"`
	Note     string   `json:"note"`
}

// Plan 是判定结果：承载方式 + 隧道清单 + 配置文件 + 操作步骤
type Plan struct {
	Protocol  string       `json:"protocol"`
	Mode      string       `json:"mode"`
	Title     string       `json:"title"`
	Backend   string       `json:"backend"`
	Transport string       `json:"transport"`
	Tunnels   []TunnelSpec `json:"tunnels,omitempty"`
	Files     []ConfigFile `json:"files"`
	Steps     []string     `json:"steps"`
	Warnings  []string     `json:"warnings"`
	Client    ClientHint   `json:"client"`

	// TitleKey 是页面用的词条 id，理由同 Protocol
	TitleKey string `json:"-"`
}

// BuildPlan 先判定承载方式，再生成配置。判定为 edge-only 的协议不返回隧道清单，
// 免得用户照着映射出一个收不到 GRE/ESP 的端口。
// 拓扑为 direct 时一个隧道都不生成：公网端口由守护进程自己绑。
func BuildPlan(req Request) (*Plan, error) {
	p, ok := Lookup(req.Protocol)
	if !ok {
		return nil, fmt.Errorf("unsupported vpn protocol %q, supported: %s", req.Protocol, strings.Join(names(), ", "))
	}
	mode := NormalizeMode(req.Mode)
	direct := mode == ModeDirect
	pool, err := parsePool(req.Pool)
	if err != nil {
		return nil, err
	}
	publicHost := strings.TrimSpace(req.PublicHost)
	plan := &Plan{
		Protocol:  p.Name,
		Mode:      mode,
		Title:     p.Title,
		TitleKey:  p.TitleKey,
		Backend:   p.Backend,
		Transport: p.Transport,
	}
	if direct {
		// 直连没有隧道这一层，承载方式的说法跟着变，否则页面上会写「可走隧道」却一条隧道都没有
		plan.Transport = "direct"
	}
	if publicHost == "" {
		publicHost = "vpn.example.com"
		plan.Warnings = append(plan.Warnings,
			"没有给 public_host，示例配置里的地址用了占位值 vpn.example.com，落盘前请替换成真实公网地址")
	}
	dns := splitDNS(req.DNS)

	switch p.Name {
	case "socks5":
		// nps 自己终结 SOCKS5：既不需要账号文件，也不需要 accel-ppp / strongSwan，
		// 只要一条 tcp 隧道把入口放出去，npc 侧按客户端请求的目标地址发起连接。
		plan.Tunnels = []TunnelSpec{{
			Mode:   "socks5",
			Port:   socks5Port,
			Remark: p.Title + " 代理入口（target 留空）",
		}}
		plan.Steps = append(plan.Steps,
			"在 nps 上建一条 socks5 隧道，端口 "+strconv.Itoa(socks5Port)+"（结果里的「新建隧道」已预填，target 保持为空）",
			"客户端把 SOCKS5 代理指向 "+publicHost+":"+strconv.Itoa(socks5Port)+"，出口就是该隧道绑定的客户端所在内网",
			"用隧道编辑页的 IP 白名单限制来源，或只让内网访问该端口",
		)
		plan.Warnings = append(plan.Warnings,
			"SOCKS5 只承载 TCP：BIND 与 UDP ASSOCIATE 会被拒绝，需要 UDP 时改用 mode=udp 隧道",
			"SOCKS5 协议本身不带认证：能连到该端口的人都能借内网出口上网，务必配 IP 白名单",
			"公网到 nps 这一段是 SOCKS5 明文；nps 到 npc 的隧道段是加密的，两者不要混为一谈",
		)
		plan.Client = ClientHint{
			Server: publicHost + ":" + strconv.Itoa(socks5Port),
			Kind:   "SOCKS5",
			Note:   "浏览器/curl 填 socks5://" + publicHost + ":" + strconv.Itoa(socks5Port) + "，需要远端解析域名时用 socks5h://",
		}
	case "pptp":
		if err := requireUsers(req.Users); err != nil {
			return nil, err
		}
		plan.Files = append(plan.Files, ConfigFile{
			Path:    "/etc/accel-ppp.conf",
			Content: accelConfigFor(accelSections(req, p, ""), pool, dns, certPair{}, accelCLIDefaultPassword),
		})
		plan.Steps = append(plan.Steps, accelInstallSteps(direct)...)
		plan.Steps = append(plan.Steps,
			"落盘 /etc/accel-ppp.conf（见 files）",
			"上游安全组/防火墙放行 TCP 1723 与 IP 协议 47（GRE）——GRE 没有端口，只放行 1723 会握手成功但数据不通",
			snatStep(pool.CIDR),
			"systemctl enable --now accel-ppp，再用 ss -lntp | grep 1723 确认是 accel-pppd 在听",
		)
		plan.Warnings = append(plan.Warnings,
			"数据面 GRE 是 IP 协议 47，防火墙必须按协议放行而不是按端口放行；只开 1723 会「拨号成功但打不开网页」",
			"PPTP 的 MPPE 是 RC4-128 弱加密，且 MS-CHAPv2 已被证明可离线破解，只建议给必须兼容的老设备用",
			greTopologyWarning(direct),
		)
		plan.Client = ClientHint{
			Server:   publicHost,
			Kind:     "PPTP",
			Accounts: accountLines(req.Users),
			Note:     "Windows 新建「VPN 连接」选 PPTP，地址填 " + publicHost + "；NAT 后面连不上是 GRE 被丢，换 SSTP",
		}
	case "l2tp":
		if err := requireUsers(req.Users); err != nil {
			return nil, err
		}
		bind := ""
		if !direct {
			target, err := tunnelTarget(req.Target, 1701, plan)
			if err != nil {
				return nil, err
			}
			plan.Tunnels = tunnelSpecs(p, target)
			bind = bindForTarget(target)
		}
		plan.Files = append(plan.Files, ConfigFile{
			Path:    "/etc/accel-ppp.conf",
			Content: accelConfigFor(accelSections(req, p, bind), pool, dns, certPair{}, accelCLIDefaultPassword),
		})
		if strings.TrimSpace(req.PSK) == "" {
			plan.Warnings = append(plan.Warnings, "没有给 psk：IPsec 阶段需要预共享密钥，strongSwan 侧请参考 ipsec 协议生成的配置补上")
		}
		plan.Steps = append(plan.Steps, accelInstallSteps(direct)...)
		plan.Steps = append(plan.Steps,
			"落盘 /etc/accel-ppp.conf（见 files），再 systemctl enable --now accel-ppp",
		)
		if direct {
			plan.Steps = append(plan.Steps,
				"IPsec 侧用 strongSwan 起 IKEv1 PSK + forceencaps=yes，让 ESP 封进 UDP 4500",
				"放行 UDP 1701、500、4500（守护进程与 strongSwan 自己听这三个端口，nps 不参与）",
			)
		} else {
			plan.Steps = append(plan.Steps,
				"在 nps 上建 files 对应的隧道（target 指向内网 accel-pppd）",
				"IPsec 侧用 strongSwan 起 IKEv1 PSK + forceencaps=yes，让 ESP 封进 UDP 4500",
				"服务端放行 UDP 1701、500、4500；udp 隧道已把这些端口映射到公网",
			)
		}
		plan.Steps = append(plan.Steps,
			snatStep(pool.CIDR),
		)
		plan.Client = ClientHint{
			Server:   publicHost,
			Kind:     "L2TP/IPSec PSK",
			Accounts: accountLines(req.Users),
			Note:     "各平台都把 L2TP 的 IPsec 预共享密钥填成 psk，认证方式选 MS-CHAPv2",
		}
	case "sstp":
		if err := requireUsers(req.Users); err != nil {
			return nil, err
		}
		cn := strings.TrimSpace(req.CertCN)
		if cn == "" {
			cn = publicHost
		}
		cert := certPair{CertFile: certDir + "/sstp.pem", KeyFile: certDir + "/sstp.key"}
		bind := ""
		if !direct {
			target, err := tunnelTarget(req.Target, 443, plan)
			if err != nil {
				return nil, err
			}
			plan.Tunnels = tunnelSpecs(p, target)
			bind = bindForTarget(target)
		}
		plan.Files = append(plan.Files, ConfigFile{
			Path:    "/etc/accel-ppp.conf",
			Content: accelConfigFor(accelSections(req, p, bind), pool, dns, cert, accelCLIDefaultPassword),
		})
		plan.Steps = append(plan.Steps,
			"生成自签证书（生产环境换成正式证书，SAN 必须包含客户端连接的域名）："+
				"openssl req -x509 -nodes -days 3650 -newkey rsa:2048 -keyout "+cert.KeyFile+
				" -out "+cert.CertFile+" -subj /CN="+cn+" -addext subjectAltName=DNS:"+cn,
		)
		plan.Steps = append(plan.Steps, accelInstallSteps(direct)...)
		plan.Steps = append(plan.Steps,
			"落盘 /etc/accel-ppp.conf（见 files）",
		)
		if direct {
			// 直连：没有隧道这一层，把 443 直接交给 accel-pppd
			plan.Steps = append(plan.Steps,
				"这台机器上不要有其他程序占 443（nps 的 https_proxy_port 必须留空），否则 accel-pppd 绑不上",
				"systemctl restart accel-ppp，然后用 ss -lntp | grep 443 确认是 accel-pppd 在听",
			)
		} else {
			plan.Steps = append(plan.Steps,
				"在 nps 上建 files 对应的 tcp 443 隧道；服务端 443 被 web 占用时改隧道端口，同时把证书 SAN 与客户端地址改成新端口对应的域名",
			)
		}
		plan.Steps = append(plan.Steps,
			"放行公网 443（云安全组同样要放行）",
			snatStep(pool.CIDR),
			"客户端填 https://"+cn+"，证书是自签时需要在客户端信任该证书",
		)
		plan.Warnings = append(plan.Warnings,
			"证书 CN/SAN 与客户端地址不一致时，Windows 会直接报「服务器证书无效」并断开，SSTP 不会降级",
			"客户端只能连 443：Windows/iOS/Android 自带的 SSTP 客户端固定用 443，界面上没有端口设置项，"+
				"所以 nps 的 https_proxy_port 必须留空把 443 让出来——改成 1443 这类端口客户端根本连不上",
			"自签证书必须带 serverAuth 用途（-addext extendedKeyUsage=serverAuth），否则 Windows 报 0x800B0109 证书无效",
		)
		if direct {
			plan.Warnings = append(plan.Warnings,
				"直连模式下客户端拨号失败的排查顺序是：ss -lntp 看 443 有没有 accel-pppd、"+
					"journalctl -u accel-ppp 看握手日志、最后才是证书。后台「服务端 VPN」页的后端探测能直接告诉你第一项")
		}
		if bind != "" {
			plan.Warnings = append(plan.Warnings,
				"accel-pppd 的 bind 按目标写成了 "+bind+"：公网 443 归 nps，守护进程只听本机；"+
					"客户端仍然连 443（别把客户端地址也改成 10443），没写 bind 时它会去抢 443 并与 nps 撞车")
		}
		plan.Client = ClientHint{
			Server:   "https://" + cn,
			Kind:     "SSTP",
			Accounts: accountLines(req.Users),
			Note:     "Windows 自带 SSTP 客户端；Linux 用 sstp-client，macOS 需要额外客户端",
		}
	case "ikev2":
		if err := requireUsers(req.Users); err != nil {
			return nil, err
		}
		if strings.TrimSpace(req.PSK) != "" {
			plan.Warnings = append(plan.Warnings, "IKEv2 计划里给了 psk：EAP 认证用不到 psk，同一份 secrets 里两种认证只能选一种")
		}
		if !direct {
			target, err := tunnelTarget(req.Target, 500, plan)
			if err != nil {
				return nil, err
			}
			plan.Tunnels = tunnelSpecs(p, target)
		}
		cn := strings.TrimSpace(req.CertCN)
		if cn == "" {
			cn = publicHost
		}
		plan.Files = append(plan.Files, ConfigFile{
			Path:    "/etc/swanctl/swanctl.conf",
			Content: swanctlConf(p, pool, dns, req.Users, "", cn),
		})
		// Debian/Ubuntu 的 strongswan 元包只拉 charon-systemd + swanctl：不含 pki
		// （strongswan-pki 是独立包），也不含 eap-mschapv2 / eap-identity 插件
		// （分别在 libcharon-extauth-plugins、libcharon-extra-plugins）。缺任何一个，
		// 客户端拿到的都只是「尝试的 VPN 隧道失败」：没有 pki 就生成不了证书，
		// 没有插件则 EAP 身份交换或认证被 charon 直接拒掉。
		plan.Steps = append(plan.Steps,
			installStep(direct, "strongSwan")+"：apt-get install -y strongswan strongswan-pki "+
				"libcharon-extauth-plugins libcharon-extra-plugins"+
				"（strongswan-pki 提供 pki 命令；libcharon-extauth-plugins 提供 eap-mschapv2；"+
				"libcharon-extra-plugins 提供 eap-identity，EAP 身份交换必需。RHEL 系改用 dnf install strongswan，"+
				"装完用 pki --version 与 swanctl --version 自检缺哪个）",
			// 三条硬要求：文件名与配置里的 certs 对上、serverAuth EKU（Windows 必查）、
			// IP 走 @ 前缀的 DNS 型 SAN（iPAddress 型会让 Windows 报 13801）
			"生成服务端证书，整段照抄。文件名必须是 "+cn+".pem：配置里 certs = "+cn+".pem 按这个名字"+
				"去 x509 目录找证书，对不上时证书交换起不来，客户端只报「尝试的 VPN 隧道失败」；"+
				"--flag serverAuth 是 Windows 的硬性要求，IP 用 @ 前缀写成 DNS 型 SAN（iPAddress 型报 13801）：",
			"mkdir -p /etc/swanctl/{x509,x509ca,private} && "+
				"pki --gen --type rsa --size 4096 --outform pem > /etc/swanctl/private/server.key && "+
				"pki --self --ca --lifetime 3650 --in /etc/swanctl/private/server.key --type rsa "+
				`--dn "CN=VPN-CA" --outform pem > /etc/swanctl/x509ca/ca.pem && `+
				"pki --pub --in /etc/swanctl/private/server.key --type rsa | "+
				`pki --issue --lifetime 1825 --cacert /etc/swanctl/x509ca/ca.pem --type rsa `+
				`--dn "CN=`+cn+`" --san `+sanArg(cn)+` --flag serverAuth --flag ikeIntermediate `+
				"--outform pem > /etc/swanctl/x509/"+cn+".pem && chmod 600 /etc/swanctl/private/server.key",
			"落盘 /etc/swanctl/swanctl.conf（见 files）",
			"启动并加载：systemctl enable --now strongswan（Debian 的 strongswan.service 里 ExecStartPost "+
				"就是 swanctl --load-all --noprompt，不用再手动执行一遍；RHEL 系启动后再 swanctl --load-all）",
			"自检三连：swanctl --list-conns 要列出 ikev2；ss -lnup | grep -E ':(500|4500)\\b' 要看到 charon；"+
				"出错看 journalctl -u strongswan -n 30 --no-pager",
		)
		if direct {
			plan.Steps = append(plan.Steps,
				"放行 UDP 500 与 4500：strongSwan 自己听这两个端口，nps 不要再开 IKEv2 入口；"+
					"云服务器还要在安全组放行 UDP 500、4500（安全组没放行时探测显示在监听，客户端照样连不上）",
				"用 ss -lnup | grep -E ':(500|4500)\\b' 确认 charon 已经在听",
			)
		} else {
			plan.Steps = append(plan.Steps,
				"在 nps 上建两条 udp 隧道，分别指向内网 strongSwan 的 500 与 4500",
			)
		}
		plan.Steps = append(plan.Steps,
			snatStep(pool.CIDR),
			"把 CA 装进客户端信任：Windows 双击 ca.pem →「安装证书」→ 存放到「受信任的根证书颁发机构」；"+
				"iOS/macOS 装同一份 CA 的描述文件。不装 CA 时客户端会报服务器证书不受信任",
			"客户端新建连接（都用系统自带客户端，不用装第三方软件）："+
				"Windows「设置 → 网络和 Internet → VPN → 添加 VPN」，VPN 类型选 IKEv2，服务器填 "+cn+
				"，登录方式选「用户名和密码」；iOS/macOS 在 VPN 设置里选 IKEv2，服务器与远程 ID 都填 "+cn,
		)
		plan.Warnings = append(plan.Warnings,
			"只放行 500 不放行 4500 时，前半段协商成功、数据面不通：NAT 后面的客户端一定会走 NAT-T",
			"本计划的 IKEv2 用 EAP 账号密码认证。Windows 自带客户端不支持 IKEv2+PSK："+
				"想要 PSK 请改用 ipsec 协议（IKEv1/L2TP/IPsec），或 strongSwan App / ShrewSoft 这类第三方客户端",
			"部分 Windows 客户端会把用户名发成「域名\\用户名」，secrets 里配的是纯用户名，对不上就认证失败："+
				"客户端只填用户名，或把 swanctl.conf 里该账号的 id 改成客户端实际发送的写法",
		)
		plan.Client = ClientHint{
			Server:   cn,
			Kind:     "IKEv2",
			Accounts: accountLines(req.Users),
			Note:     "Windows/iOS/macOS 都自带 IKEv2 客户端（EAP 用户名密码），先导入 CA 再连；连不上看 journalctl -u strongswan",
		}
	case "ipsec":
		if strings.TrimSpace(req.PSK) == "" {
			return nil, errors.New("ipsec requires psk: IKEv1 预共享密钥不能为空")
		}
		cn := strings.TrimSpace(req.CertCN)
		if cn == "" {
			cn = publicHost
		}
		plan.Files = append(plan.Files, ConfigFile{
			Path:    "/etc/swanctl/swanctl.conf",
			Content: swanctlConf(p, pool, dns, nil, req.PSK, cn),
		})
		plan.Steps = append(plan.Steps,
			installStep(direct, "strongSwan")+"：apt-get install -y strongswan（IKEv1 PSK 不需要 pki 与 EAP 插件，元包就够）",
			"落盘 /etc/swanctl/swanctl.conf（见 files）",
			"swanctl --load-all（或 systemctl restart strongswan）",
			"放行 UDP 500 与 IP 协议 50（ESP）；两端都开 forceencaps=yes 后方可改用 udp 4500",
			snatStep(pool.CIDR),
		)
		plan.Warnings = append(plan.Warnings,
			"配置里已经是 forceencaps=yes（NAT-T），客户端必须也支持才走 UDP 4500；老设备可能只发原生 ESP",
			greTopologyWarning(direct),
		)
		plan.Client = ClientHint{
			Server: cn,
			Kind:   "IPsec/IKEv1 PSK",
			Note:   "客户端预共享密钥填同样的 psk；纯公网站点互联建议改用 IKEv2",
		}
	default:
		return nil, fmt.Errorf("unsupported vpn protocol %q", p.Name)
	}

	if p.Backend == "accel-pppd" {
		plan.Warnings = append(plan.Warnings,
			"账号单独落盘到 /etc/accel-ppp/chap-secrets（pppd 格式：「登录名」 * 「密码」 *），[chap-secrets] 段只引路径；后台改了账号要重新落盘这个文件")
		plan.Steps = append(plan.Steps,
			"给 /var/log/accel-ppp 配 logrotate（长期运行不轮转会写满磁盘）："+
				"printf '/var/log/accel-ppp/*.log {\\n daily\\n rotate 7\\n compress\\n missingok\\n}\\n' > /etc/logrotate.d/accel-ppp")
		// 在线客户端由 nps 直接采集（[cli] + accel-cmd + sysfs），不再让边界机跑上报脚本：
		// accel-ppp 的 ip-up 只给 PEERNAME / CALLING_SID，拿不到接口名与分配地址，
		// 而且 ip-up 只能写全局段，多协议共用一份配置时区分不出协议名。
		plan.Steps = append(plan.Steps,
			"在线客户端不用你配：配置里的 [cli] 段（只监听 127.0.0.1:2001）让 nps 能直接读会话表，"+
				"重启守护进程后「在线客户端」页就会显示账号、协议、地址与流量")
		if strings.TrimSpace(req.ReportURL) != "" || strings.TrimSpace(req.ReportKey) != "" {
			plan.Warnings = append(plan.Warnings,
				"本次已不再使用上报脚本：边界机与 nps 同机时不需要 NPS_API / NPS_KEY，"+
					"只有守护进程装在另一台机器时才需要外部上报")
		}
	}
	if p.Backend == "strongSwan" {
		plan.Warnings = append(plan.Warnings,
			"strongSwan 没有 ip-up 脚本，本次不生成上报脚本：IKEv2/IPsec 的在线客户端需要由边界机"+
				"自行轮询 swanctl --list-sas 后 POST 到 /api/v1/vpn/sessions，否则后台只显示 0 个在线")
	}
	if p.TunnelMode == "udp" && !direct {
		plan.Warnings = append(plan.Warnings,
			"隧道侧按来源地址维护 UDP 会话、空闲 120 秒回收：SA 建成后若长时间没有业务报文，"+
				"又关掉了客户端自带的 NAT-T keepalive，下次发包会从新端口进来导致 SA 失配。"+
				"保持客户端默认 keepalive（Windows / strongSwan 默认 20~30 秒一次）即可")
	}
	if plan.Transport == TransportEdge {
		plan.Warnings = append(plan.Warnings,
			"没有生成 nps 隧道：该协议的数据面无法被 TCP/UDP 隧道承载")
	}
	if direct {
		plan.Warnings = append(plan.Warnings,
			"直连模式：公网端口由守护进程自己占用，nps 只生成配置与显示状态。"+
				"nps 的域名代理（http_proxy_port / https_proxy_port）不能与这些端口重叠，否则守护进程会绑不上")
	}
	// 账号单独成文件：accel-pppd 的 [chap-secrets] 段只认一个文件路径，
	// 把账号直接写进那个段等于没有账号（实机上客户端只会认证失败）
	if p.Backend == "accel-pppd" {
		plan.Files = append(plan.Files, ConfigFile{
			Path:    accelSecretsPath,
			Content: accelSecrets(req.Users),
		})
	}
	return plan, nil
}

// accelSections 拼出配置里要写的 ctrl 段：当前协议 + 同机其它已启用的 accel 协议。
// 中继模式下当前协议必须钉在转发目标上，其它协议用各自的默认端口。
func accelSections(req Request, current Protocol, relayBind string) []accelSection {
	out := []accelSection{{
		Name: current.Name,
		Bind: pickBind(relayBind, listenBind(req.ListenPort, current.Name)),
	}}
	for _, name := range req.ExtraProtocols {
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" || name == current.Name {
			continue
		}
		// 只有 accel 管的协议才有对应 ctrl 段
		if accelDefaultPort(name) == 0 {
			continue
		}
		out = append(out, accelSection{Name: name})
	}
	return out
}

// listenBind 把直连时用户选的端口变成 accel-pppd 的 bind/port 片段。
// SSTP 的默认端口是 443，而 443 通常已经被 nps 自己的域名代理占着，
// 能不能改端口直接决定它能不能起来。
func listenBind(port int, name string) string {
	if port <= 0 || port == accelDefaultPort(name) {
		return ""
	}
	return "0.0.0.0:" + strconv.Itoa(port)
}

// pickBind 中继优先：那条链路必须钉在转发目标上；否则用直连端口。
func pickBind(relay, direct string) string {
	if relay != "" {
		return relay
	}
	return direct
}

// installStep 区分两种拓扑该在哪台机器上装守护进程。
// 直连时就是 nps 所在的这台，不需要另找一台「边界机」。
func installStep(direct bool, backend string) string {
	if direct {
		return "在 nps 所在这台服务器上安装 " + backend + "（它自己就是出口，不再需要额外的边界机）"
	}
	return "在边界机安装 " + backend
}

// snatStep 是手工部署时的转发 + SNAT + MSS 钳制。
//
// MSS 钳制不能漏：实机验证过，accel-pppd 建的 ppp0 是 1396 字节，而 Windows 按 1400
// 发包，1397~1400 的 TLS 握手包在服务端被静默丢弃——现象是能拨上、能 ping 通网关、
// 网页却一直转圈，用户只会说「连上了但没网」。一键部署已经把这三条落成开机单元，
// 这里给的是同样的内容，供不用一键部署的人照抄。
func snatStep(cidr string) string {
	return "开启转发 + SNAT + MSS 钳制（三者缺一个都表现为「连上了但上不了网」）：" +
		"sysctl -w net.ipv4.ip_forward=1 && " +
		"iptables -t nat -A POSTROUTING -s " + cidr + " -j MASQUERADE && " +
		"iptables -t mangle -A FORWARD -p tcp --tcp-flags SYN,RST SYN -j TCPMSS --clamp-mss-to-pmtu"
}

// accelInstallSteps 给出 accel-ppp 的安装三步。
//
// 不再写「apt install accel-ppp」：Debian/Ubuntu 官方源里没有这个包
// （deb.debian.org pool/main 与 archive.ubuntu.com pool/universe 均 404，
// 用户实机执行 apt 也直接报 Unable to locate package），照那句做必然失败。
// 依赖按上游 README：CMake ≥3.10、OpenSSL 开发文件、PCRE2 开发文件。
// prefix 固定 /usr 是为了让二进制落在 /usr/sbin/accel-pppd，与上游
// contrib 的 systemd 单元（ExecStart=/usr/sbin/accel-pppd -d -c /etc/accel-ppp.conf）
// 对上，装完不用改单元。
func accelInstallSteps(direct bool) []string {
	return []string{
		installStep(direct, "accel-ppp") + "，先查源里有没有：apt-get update && apt-cache policy accel-ppp",
		"源里没有 candidate 就编译（Debian/Ubuntu 官方源通常就没有）：" +
			"apt-get install -y cmake build-essential libssl-dev libpcre2-dev git && " +
			"git clone --depth 1 https://github.com/accel-ppp/accel-ppp.git /tmp/accel-ppp && " +
			"cmake -S /tmp/accel-ppp -B /tmp/accel-ppp/build -DCMAKE_BUILD_TYPE=Release -DCMAKE_INSTALL_PREFIX=/usr && " +
			"cmake --build /tmp/accel-ppp/build -j$(nproc) && cmake --install /tmp/accel-ppp/build",
		"装 systemd 单元（用上游 contrib 那份，路径与上面的 prefix=/usr 一致）：" +
			"install -m644 /tmp/accel-ppp/contrib/accel-ppp.service /etc/systemd/system/ && systemctl daemon-reload",
	}
}

// sanArg 决定 pki --san 的写法。
// 按 strongSwan 的 Windows 证书要求文档：客户端连的 IP 必须放进 dNSName 型
// SAN，iPAddress 型会让 Windows 直接报 13801；pki 里用 @ 前缀强制走 DNS 型。
// 域名本来就写成 DNS 型，原样给。
func sanArg(host string) string {
	host = strings.TrimSpace(host)
	if net.ParseIP(host) != nil {
		return "@" + host
	}
	return host
}

// greTopologyWarning 说明 GRE / ESP 这类无端口协议与拓扑的关系
func greTopologyWarning(direct bool) string {
	if direct {
		return "GRE / ESP 没有端口，只能由这台服务器上的守护进程直接收发：" +
			"直连模式正是这种情况，所以 PPTP 与原生 IPsec 在单机上是可以跑通的"
	}
	return "当前拓扑是中继：GRE / ESP 没有端口，nps 转发不了。要么改用直连模式（守护进程与 nps 同机），" +
		"要么让守护进程自己绑在公网地址上"
}

// tunnelSpecs 把协议声明的端口转成隧道清单。第二条及以后的端口复用 target 的地址、
// 换成对应端口，IKEv2 的 500/4500 就是这样成对出现的。
func tunnelSpecs(p Protocol, target string) []TunnelSpec {
	host, _, err := net.SplitHostPort(target)
	if err != nil {
		host = target
	}
	var out []TunnelSpec
	for _, port := range p.Ports {
		if port.Proto != p.TunnelMode {
			continue
		}
		out = append(out, TunnelSpec{
			Mode:   p.TunnelMode,
			Port:   port.Port,
			Target: net.JoinHostPort(host, strconv.Itoa(port.Port)),
			Remark: p.Title + " " + port.Purpose,
		})
	}
	return out
}

// tunnelTarget 校验内网 VPN 服务端地址，没写端口时补上协议默认端口
func tunnelTarget(raw string, defPort int, plan *Plan) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		plan.Warnings = append(plan.Warnings,
			"没有给 target，隧道清单里用了占位地址 10.0.0.1:"+strconv.Itoa(defPort)+"，请替换成内网 VPN 服务端地址")
		return net.JoinHostPort("10.0.0.1", strconv.Itoa(defPort)), nil
	}
	if host, port, err := net.SplitHostPort(raw); err == nil {
		if host == "" || port == "" {
			return "", fmt.Errorf("invalid target %q, want host:port", raw)
		}
		return raw, nil
	}
	return net.JoinHostPort(raw, strconv.Itoa(defPort)), nil
}

// bindForTarget 决定要不要在守护进程配置里写 bind。
// 只有目标在本机回环（nps 自己把公网端口转到同一台机器上的守护进程）时才写：
// 那种场景下 accel-pppd 必须正好听在中继的转发地址上，不写就会按协议默认端口
// 去抢 443 并与 nps 撞车，中继把流量转到 10443 时也没有进程应答。
// 目标填的是内网另一台机器时不写 —— 绑到 127.0.0.1 会让那台机器只接受本机连接。
func bindForTarget(target string) string {
	host, _, err := net.SplitHostPort(target)
	if err != nil {
		return ""
	}
	switch strings.ToLower(host) {
	case "127.0.0.1", "localhost", "::1":
		return target
	}
	return ""
}

// poolSpec 是从 CIDR 推出的 PPP 地址池参数：
// 网关取网段第一个地址，池取网关之后到广播地址之前。
type poolSpec struct {
	CIDR string
	GW   string
	From string
	To   string
}

func parsePool(cidr string) (poolSpec, error) {
	cidr = strings.TrimSpace(cidr)
	if cidr == "" {
		cidr = DefaultPool
	}
	_, network, err := net.ParseCIDR(cidr)
	if err != nil {
		return poolSpec{}, fmt.Errorf("invalid pool %q: %w", cidr, err)
	}
	base := network.IP.To4()
	if base == nil {
		return poolSpec{}, fmt.Errorf("invalid pool %q: only IPv4 pools are supported", cidr)
	}
	ones, bits := network.Mask.Size()
	if bits-ones < 3 {
		return poolSpec{}, fmt.Errorf("invalid pool %q: need at least 4 addresses for gateway and clients", cidr)
	}
	next := func(ip net.IP, delta uint32) net.IP {
		v := binary.BigEndian.Uint32(ip.To4())
		out := make(net.IP, 4)
		binary.BigEndian.PutUint32(out, v+delta)
		return out
	}
	size := uint32(1) << uint(bits-ones)
	return poolSpec{
		CIDR: network.String(),
		GW:   next(base, 1).String(),
		From: next(base, 2).String(),
		To:   next(base, size-2).String(),
	}, nil
}

// splitDNS 把 "1.1.1.1, 8.8.8.8" 拆成列表，最多取两个
func splitDNS(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		raw = DefaultDNS
	}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		out = append(out, part)
		if len(out) == 2 {
			break
		}
	}
	if len(out) == 0 {
		return strings.Split(DefaultDNS, ",")
	}
	return out
}

func requireUsers(users []User) error {
	for _, u := range users {
		if strings.TrimSpace(u.Name) == "" || u.Password == "" {
			return errors.New("vpn user needs both name and password")
		}
	}
	if len(users) == 0 {
		return errors.New("at least one vpn user is required")
	}
	return nil
}

// accountLines 只把账号名回给调用方，密码不回显
func accountLines(users []User) []string {
	out := make([]string, 0, len(users))
	for _, u := range users {
		out = append(out, u.Name)
	}
	return out
}
