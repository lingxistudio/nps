package vpn

// 会话上报脚本。
//
// 后台要显示「在线客户端 + 实时流量」，但 nps 看不到 PPP 会话——认证与地址分配都在
// 边界机的 accel-ppp 里。所以让 accel-ppp 在会话上线/下线时把数据 POST 回
// /api/v1/vpn/sessions，nps 只存结果并展示。
//
// 脚本内容读的是 accel-ppp 传给 ip-up / ip-down 的环境变量，流量取 ppp 接口的
// sysfs 计数。/sys 里的 rx_bytes 是「服务端收到的」= 客户端上行，两边命名要对应上。

import (
	"fmt"
	"strings"
)

const (
	upScriptPath   = "/usr/local/bin/nps-vpn-up.sh"
	downScriptPath = "/usr/local/bin/nps-vpn-down.sh"
	// reportInterval 是运行期上报间隔。30 秒足够让页面看起来是实时的，
	// 又不会让上千会话的边界机把带宽花在记账上。
	reportInterval = 30
)

// accountingFiles 生成上线与下线两个脚本。reportURL / reportKey 留空时写成占位值，
// BuildPlan 会同时给一条 warning 提醒落盘前替换。
func accountingFiles(protocol, reportURL, reportKey string) []ConfigFile {
	return []ConfigFile{
		{Path: upScriptPath, Content: upScript(protocol, reportURL, reportKey)},
		{Path: downScriptPath, Content: downScript(protocol, reportURL, reportKey)},
	}
}

func upScript(protocol, reportURL, reportKey string) string {
	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	fmt.Fprintf(&b, "# 由 nps 生成：%s 会话上线时上报，运行期每 %d 秒再报一次。\n", strings.ToUpper(protocol), reportInterval)
	b.WriteString("# accel-ppp 在配置的 [ppp] 段引用：ip-up=/usr/local/bin/nps-vpn-up.sh\n")
	b.WriteString("# 环境变量取自 accel-ppp：USER=登录名、IFNAME=ppp 接口、IP=分配地址、PEER_ADDR=客户端地址。\n")
	b.WriteString("# 变量名随 accel-ppp 版本略有差异，落盘前用 `accel-pppd -h` 或 man accel-ppp 核对一遍。\n\n")
	writeScriptHead(&b, protocol, reportURL, reportKey)
	b.WriteString("flow() {\n")
	b.WriteString("    RX=0\n")
	b.WriteString("    TX=0\n")
	b.WriteString("    if [ -n \"$IFACE\" ] && [ -r \"/sys/class/net/$IFACE/statistics/rx_bytes\" ]; then\n")
	b.WriteString("        RX=$(cat \"/sys/class/net/$IFACE/statistics/rx_bytes\")\n")
	b.WriteString("        TX=$(cat \"/sys/class/net/$IFACE/statistics/tx_bytes\")\n")
	b.WriteString("    fi\n")
	b.WriteString("}\n\n")
	b.WriteString("# accel-ppp 会等 ip-up 返回才算会话建立，所以循环必须放到后台，脚本本身立刻退出\n")
	b.WriteString("(\n")
	b.WriteString("    flow\n")
	b.WriteString("    report false\n")
	b.WriteString("    while [ -n \"$IFACE\" ] && [ -d \"/sys/class/net/$IFACE\" ]; do\n")
	fmt.Fprintf(&b, "        sleep %d\n", reportInterval)
	b.WriteString("        flow\n")
	b.WriteString("        report false\n")
	b.WriteString("    done\n")
	b.WriteString("    report true\n")
	b.WriteString(") >/dev/null 2>&1 &\n")
	b.WriteString("exit 0\n")
	return b.String()
}

func downScript(protocol, reportURL, reportKey string) string {
	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	fmt.Fprintf(&b, "# 由 nps 生成：%s 会话下线时上报一次 closed，nps 把这段流量并进账号总计。\n", strings.ToUpper(protocol))
	b.WriteString("# accel-ppp 在配置的 [ppp] 段引用：ip-down=/usr/local/bin/nps-vpn-down.sh\n\n")
	writeScriptHead(&b, protocol, reportURL, reportKey)
	b.WriteString("flow() {\n")
	b.WriteString("    RX=0\n")
	b.WriteString("    TX=0\n")
	b.WriteString("    if [ -n \"$IFACE\" ] && [ -r \"/sys/class/net/$IFACE/statistics/rx_bytes\" ]; then\n")
	b.WriteString("        RX=$(cat \"/sys/class/net/$IFACE/statistics/rx_bytes\")\n")
	b.WriteString("        TX=$(cat \"/sys/class/net/$IFACE/statistics/tx_bytes\")\n")
	b.WriteString("    fi\n")
	b.WriteString("}\n\n")
	b.WriteString("flow\n")
	b.WriteString("report true\n")
	b.WriteString("exit 0\n")
	return b.String()
}

// writeScriptHead 写两个脚本共用的配置与 report 函数，保证上下线用的 key、地址一致
func writeScriptHead(b *strings.Builder, protocol, reportURL, reportKey string) {
	if strings.TrimSpace(reportURL) == "" {
		reportURL = "http://127.0.0.1:8083"
	}
	if strings.TrimSpace(reportKey) == "" {
		reportKey = "YOUR_API_KEY"
	}
	fmt.Fprintf(b, "NPS_API=%q\n", strings.TrimRight(strings.TrimSpace(reportURL), "/"))
	fmt.Fprintf(b, "NPS_KEY=%q\n", strings.TrimSpace(reportKey))
	fmt.Fprintf(b, "PROTO=%q\n", protocol)
	b.WriteString("USER_NAME=\"${USER:-}\"\n")
	b.WriteString("IFACE=\"${IFNAME:-}\"\n")
	b.WriteString("VPN_IP=\"${IP:-}\"\n")
	b.WriteString("CLIENT_IP=\"${PEER_ADDR:-}\"\n\n")
	b.WriteString("report() {\n")
	b.WriteString("    [ -z \"$USER_NAME\" ] && return 0\n")
	b.WriteString("    curl -s -m 5 -X POST \"$NPS_API/api/v1/vpn/sessions\" \\\n")
	b.WriteString("        -H \"X-Api-Key: $NPS_KEY\" -H \"Content-Type: application/json\" \\\n")
	b.WriteString("        -d \"{\\\"protocol\\\":\\\"$PROTO\\\",\\\"user\\\":\\\"$USER_NAME\\\",")
	b.WriteString("\\\"client_ip\\\":\\\"$CLIENT_IP\\\",\\\"vpn_ip\\\":\\\"$VPN_IP\\\",")
	b.WriteString("\\\"rx_bytes\\\":$RX,\\\"tx_bytes\\\":$TX,\\\"closed\\\":$1}\" >/dev/null 2>&1\n")
	b.WriteString("}\n\n")
}
