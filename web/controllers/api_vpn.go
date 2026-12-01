package controllers

// /api/v1/vpn：VPN 服务端的部署计划。
// nps 不实现 VPN 协议栈，这里只做两件事：
//  1. 判定协议在当前拓扑下能不能被 nps 隧道承载（GRE / 原生 ESP 不能）；
//  2. 生成 accel-pppd / strongSwan 的配置文本与操作步骤。
//
// 接口只计算、不落盘：写 /etc 与重启服务需要 root，交给部署脚本比交给 web 进程安全。

import (
	"net/http"

	"ehang.io/nps/server/vpn"
)

// VpnProtocols 返回各协议的承载方式、端口要求与限制说明
func (s *ApiController) VpnProtocols() {
	if !s.apiGuard(false) {
		return
	}
	s.apiOK(http.StatusOK, map[string]interface{}{"protocols": vpn.Protocols()})
}

// VpnPlan 生成部署计划（隧道清单 + 配置文件 + 步骤 + 提示）
func (s *ApiController) VpnPlan() {
	if !s.apiGuard(false) {
		return
	}
	var req vpn.Request
	if err := s.apiBody(&req); err != nil {
		s.apiFail(http.StatusBadRequest, apiCodeInvalidArgument, err.Error())
		return
	}
	plan, err := vpn.BuildPlan(req)
	if err != nil {
		s.apiFail(http.StatusBadRequest, apiCodeInvalidArgument, err.Error())
		return
	}
	s.apiLog("vpn plan", "protocol=%s transport=%s tunnels=%d", plan.Protocol, plan.Transport, len(plan.Tunnels))
	s.apiOK(http.StatusOK, plan)
}
