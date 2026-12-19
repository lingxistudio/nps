package routers

import (
	"strings"

	"ehang.io/nps/server/aiproxy"
	"ehang.io/nps/server/vpn"
	"ehang.io/nps/web/controllers"
	"github.com/astaxie/beego"
	"github.com/astaxie/beego/context"
)

// noCacheStatic 让 /static/ 下的文件每次都带 If-Modified-Since 回源。
// beego 的静态文件响应没有 Cache-Control，浏览器会按启发式规则自己定有效期，
// 于是升级后页面还在用旧的 languages.xml：新增的 langtag 会原样显示成
// Missing language string "xxx"，用户只能强刷才恢复。
func noCacheStatic(ctx *context.Context) {
	if strings.Contains(ctx.Request.URL.Path, "/static/") {
		ctx.Output.Header("Cache-Control", "no-cache")
	}
}

// vpnAccountWrites 是 VPN 账号的写操作路径。beego 的 AutoRouter 会把
// AccountSave 直接映射成 /vpn/accountsave，地址挤在一起不好读，
// 这几条显式声明成 /vpn/account/save 这样的两段式。
var vpnAccountWrites = [][2]string{
	{"/vpn/account/save", "AccountSave"},
	{"/vpn/account/toggle", "AccountToggle"},
	{"/vpn/account/password", "AccountPassword"},
	{"/vpn/account/delete", "AccountDelete"},
	{"/vpn/service/save", "ServiceSave"},
	{"/vpn/service/remove", "ServiceRemove"},
	{"/vpn/service/deploy", "ServiceDeploy"},
	{"/vpn/service/deploy/status", "ServiceDeployStatus"},
}

func Init() {
	// beego 在 BeforeRouter 之前就把 /static/ 交给 serverStaticRouter 了，
	// 所以这个头必须挂在 BeforeStatic 上，否则对静态文件完全不执行。
	beego.InsertFilter("/*", beego.BeforeStatic, noCacheStatic)
	// REST API 固定挂在 /api/v1，脚本与 CI 不受 web_base_url 影响；
	// 反向代理到子路径部署时，再额外挂一份到 web_base_url 下面。
	beego.AddNamespace(apiNamespace("/api/v1"))
	web_base_url := beego.AppConfig.String("web_base_url")
	if len(web_base_url) > 0 {
		beego.AddNamespace(apiNamespace(strings.TrimRight(web_base_url, "/") + "/api/v1"))
		ns := beego.NewNamespace(web_base_url,
			beego.NSRouter("/", &controllers.IndexController{}, "*:Index"),
			beego.NSAutoRouter(&controllers.IndexController{}),
			beego.NSAutoRouter(&controllers.LoginController{}),
			beego.NSAutoRouter(&controllers.ClientController{}),
			beego.NSAutoRouter(&controllers.AuthController{}),
			beego.NSAutoRouter(&controllers.SettingController{}),
			beego.NSAutoRouter(&controllers.VpnController{}),
			beego.NSAutoRouter(&controllers.AiController{}),
		)
		for _, route := range vpnAccountWrites {
			ns.Router(route[0], &controllers.VpnController{}, "post:"+route[1])
		}
		// 部署进度是轮询的，必须同时认 GET：上面那批统一注册成 post:
		ns.Router("/vpn/service/deploy/status", &controllers.VpnController{}, "get:ServiceDeployStatus")
		beego.AddNamespace(ns)
	} else {
		beego.Router("/", &controllers.IndexController{}, "*:Index")
		beego.AutoRouter(&controllers.IndexController{})
		beego.AutoRouter(&controllers.LoginController{})
		beego.AutoRouter(&controllers.ClientController{})
		beego.AutoRouter(&controllers.AuthController{})
		beego.AutoRouter(&controllers.SettingController{})
		beego.AutoRouter(&controllers.VpnController{})
		for _, route := range vpnAccountWrites {
			beego.Router(route[0], &controllers.VpnController{}, "post:"+route[1])
		}
		beego.Router("/vpn/service/deploy/status", &controllers.VpnController{}, "get:ServiceDeployStatus")
		beego.AutoRouter(&controllers.AiController{})
	}
	// 下游 API Key 表先载入：代理构造时要拿到它做鉴权
	aiproxy.StartKeysFromConfig()
	// Antigravity 账号先载入：AI 反代构造时要拿到账号管理，
	// 有账号的请求就不再需要 ai_proxy_key。
	aiproxy.StartAntigravityFromConfig()
	// AI 反代起在独立端口，挂在 web 端口之外；未配置 ai_proxy_port 时什么都不做。
	// 端口被占用只打日志，不影响后台与隧道。
	aiproxy.StartFromConfig()
	// 上次标记为启用的 VPN 服务端入口重新拉起来。单个端口绑不上只打日志，
	// 不能因为一个 VPN 入口让整个后台起不来。
	vpn.GetServices().Restore()
	// 在线客户端采集：每 10 秒读一次 accel-ppp 的会话表并同步 ppp 接口计数。
	// accel-pppd 没装 / 没配 [cli] 时只记一次原因，不影响其它功能。
	vpn.StartCollector()
}

// apiNamespace 注册 /api/v1 下的全部路由。
// 认证在 ApiController.apiGuard 里统一完成，这里只负责路径到方法的映射。
func apiNamespace(prefix string) *beego.Namespace {
	return beego.NewNamespace(prefix,
		beego.NSRouter("/health", &controllers.ApiPublicController{}, "get:Health"),
		beego.NSRouter("/status", &controllers.ApiController{}, "get:Status"),

		beego.NSRouter("/tunnels", &controllers.ApiController{}, "get:ListTunnels;post:CreateTunnel"),
		beego.NSRouter("/tunnels/:id", &controllers.ApiController{}, "get:GetTunnel;put:UpdateTunnel;patch:UpdateTunnel;delete:DeleteTunnel"),
		beego.NSRouter("/tunnels/:id/start", &controllers.ApiController{}, "post:StartTunnel"),
		beego.NSRouter("/tunnels/:id/stop", &controllers.ApiController{}, "post:StopTunnel"),

		beego.NSRouter("/clients", &controllers.ApiController{}, "get:ListClients;post:CreateClient"),
		beego.NSRouter("/clients/:id", &controllers.ApiController{}, "get:GetClient;put:UpdateClient;patch:UpdateClient;delete:DeleteClient"),

		beego.NSRouter("/hosts", &controllers.ApiController{}, "get:ListHosts;post:CreateHost"),
		beego.NSRouter("/hosts/:id", &controllers.ApiController{}, "get:GetHost;delete:DeleteHost"),

		beego.NSRouter("/vpn/protocols", &controllers.ApiController{}, "get:VpnProtocols"),
		beego.NSRouter("/vpn/plan", &controllers.ApiController{}, "post:VpnPlan"),

		beego.NSRouter("/vpn/accounts", &controllers.ApiController{}, "get:VpnAccounts;post:CreateVpnAccount"),
		beego.NSRouter("/vpn/accounts/:id", &controllers.ApiController{}, "patch:UpdateVpnAccount;put:UpdateVpnAccount;delete:DeleteVpnAccount"),

		beego.NSRouter("/vpn/sessions", &controllers.ApiController{}, "get:VpnSessions;post:VpnSessionReport"),

		beego.NSRouter("/ai/status", &controllers.ApiController{}, "get:AiStatus"),
	)
}
