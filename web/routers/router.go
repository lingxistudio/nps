package routers

import (
	"strings"

	"ehang.io/nps/web/controllers"
	"github.com/astaxie/beego"
)

// vpnAccountWrites 是 VPN 账号的写操作路径。beego 的 AutoRouter 会把
// AccountSave 直接映射成 /vpn/accountsave，地址挤在一起不好读，
// 这几条显式声明成 /vpn/account/save 这样的两段式。
var vpnAccountWrites = [][2]string{
	{"/vpn/account/save", "AccountSave"},
	{"/vpn/account/toggle", "AccountToggle"},
	{"/vpn/account/password", "AccountPassword"},
	{"/vpn/account/delete", "AccountDelete"},
}

func Init() {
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
		)
		for _, route := range vpnAccountWrites {
			ns.Router(route[0], &controllers.VpnController{}, "post:"+route[1])
		}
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
	}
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
	)
}
