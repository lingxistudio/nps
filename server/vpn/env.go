package vpn

// 外部守护进程的「本机现状」：装了没有、能托管它的 systemd 在不在、
// 当前进程有没有权限装。
//
// 这一层单独抽出来，是因为「一键启用」失败的绝大多数情形都是前置条件不满足，
// 而不是命令写错：非 Linux、非 root、没有 systemd、包管理器被裁掉。
// 这些结论在本机就能确定，没必要先跑一遍命令再让用户读英文报错。

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// Backend 是一个外部守护进程的静态描述。
// 这些路径取自各发行版的默认安装位置，与部署计划里生成的路径一致。
type Backend struct {
	Name     string
	Binary   string
	ConfPath string
	Service  string
}

// backends 记录每个协议由哪个守护进程提供。
// SOCKS5 没有守护进程（nps 自己就是服务端），所以不在这里。
var backends = map[string]Backend{
	"pptp":  {Name: "accel-ppp", Binary: "/usr/sbin/accel-pppd", ConfPath: "/etc/accel-ppp.conf", Service: "accel-ppp"},
	"l2tp":  {Name: "accel-ppp", Binary: "/usr/sbin/accel-pppd", ConfPath: "/etc/accel-ppp.conf", Service: "accel-ppp"},
	"sstp":  {Name: "accel-ppp", Binary: "/usr/sbin/accel-pppd", ConfPath: "/etc/accel-ppp.conf", Service: "accel-ppp"},
	"ikev2": {Name: "strongswan", Binary: "/usr/sbin/charon-systemd", ConfPath: "/etc/swanctl/swanctl.conf", Service: "strongswan"},
	"ipsec": {Name: "strongswan", Binary: "/usr/sbin/charon-systemd", ConfPath: "/etc/swanctl/swanctl.conf", Service: "strongswan"},
}

// BackendOf 返回某协议对应的守护进程。第二个返回值为 false 表示该协议没有
// 外部守护进程（SOCKS5），也就没有「一键装」这回事。
func BackendOf(protocol string) (Backend, bool) {
	b, ok := backends[strings.ToLower(strings.TrimSpace(protocol))]
	return b, ok
}

// 不能一键部署的原因，用机器码表达，页面按它取 languages.xml 词条。
// 服务端不在这里拼中文：这套判断在英文界面上也要显示。
const (
	EnvOK        = ""
	EnvNotLinux  = "os"
	EnvNotRoot   = "root"
	EnvNoSystemd = "nosystemd"
	EnvNoBackend = "nobackend"
)

// HostEnv 是本机环境的一次快照
type HostEnv struct {
	OS          string `json:"os"`
	Root        bool   `json:"root"`
	Systemd     bool   `json:"systemd"`
	Pkg         string `json:"pkg,omitempty"`
	Backend     string `json:"backend,omitempty"`
	Binary      string `json:"binary,omitempty"`
	ConfPath    string `json:"conf_path,omitempty"`
	Service     string `json:"service,omitempty"`
	Installed   bool   `json:"installed"`
	Active      bool
	Reconfigure bool `json:"active"`
	// Block 非空表示这台机器上没法一键部署，值是上面那组机器码
	Block string `json:"block,omitempty"`
}

// Deployable 表示可以直接点「一键部署」
func (e HostEnv) Deployable() bool { return e.Block == EnvOK }

// InspectBackend 检查某协议的后端在本机的现状。
//
// 顺序有讲究：先判平台与权限（这两条决定「能不能动手」），再看装没装。
// 反过来先报「未安装」，用户会去装一遍才发现根本没有 root。
func InspectBackend(protocol string) HostEnv {
	env := HostEnv{OS: hostOS()}
	b, ok := BackendOf(protocol)
	if !ok {
		env.Block = EnvNoBackend
		return env
	}
	env.Backend = b.Name
	env.Binary = b.Binary
	env.ConfPath = b.ConfPath
	env.Service = b.Service
	env.Installed = fileExists(b.Binary)
	env.Root = isRoot()
	env.Systemd = hasSystemd()
	env.Pkg = packageManager()
	env.Active = env.Installed && serviceActive(b.Service)
	// Reconfigure 表示只需重写配置并重启：这台机器上守护进程已经装好了。
	// 首次安装与改配置走同一条链路，但装包/编译那几步要整段跳过——
	// 否则用户改一个端口就得重跑一遍源码编译（几分钟）。
	env.Reconfigure = env.Installed

	switch {
	case env.OS != "linux":
		// accel-pppd 与 strongSwan 都要内核 PPP / XFRM 支持，Windows 与 macOS 上没有对应实现
		env.Block = EnvNotLinux
	case !env.Root:
		// 装包、写 /etc、起 systemd 单元都要 root，而 nps 是非交互进程，不能 sudo 要密码
		env.Block = EnvNotRoot
	case !env.Systemd:
		env.Block = EnvNoSystemd
	}
	return env
}

// 以下四个是可替换的探针，抽成变量是为了让用例能在任意平台上跑出
// 「非 Linux」「非 root」「没有 systemd」这些分支——本机是 Windows，
// 直接调真实实现只能测到第一条分支。
var (
	hostOS         = func() string { return runtime.GOOS }
	fileExists     = defaultFileExists
	isRoot         = defaultIsRoot
	hasSystemd     = defaultHasSystemd
	packageManager = defaultPackageManager
	serviceActive  = defaultServiceActive
)

func defaultFileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

func defaultIsRoot() bool {
	// Windows 上 Geteuid 返回 -1，正好落进「不是 root」
	return os.Geteuid() == 0
}

func defaultHasSystemd() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	// systemd 一定会在 /run/systemd/system 建目录；容器里通常没有
	if st, err := os.Stat("/run/systemd/system"); err != nil || !st.IsDir() {
		return false
	}
	_, err := exec.LookPath("systemctl")
	return err == nil
}

// defaultPackageManager 给出装编译依赖用的包管理器。
// 只认这三个：其余发行版（如 alpine 的 apk）需用户自己装依赖，
// 但编译那一步仍然可用。
func defaultPackageManager() string {
	for _, name := range []string{"apt-get", "dnf", "yum"} {
		if _, err := exec.LookPath(name); err == nil {
			return name
		}
	}
	return ""
}

// defaultServiceActive 问 systemd 这个单元是不是 active
func defaultServiceActive(service string) bool {
	if service == "" || runtime.GOOS != "linux" || !defaultHasSystemd() {
		return false
	}
	return exec.Command("systemctl", "is-active", "--quiet", service).Run() == nil
}
