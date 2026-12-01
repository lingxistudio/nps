package controllers

// /api/v1/vpn：VPN 服务端的部署计划。
// nps 不实现 VPN 协议栈，这里只做两件事：
//  1. 判定协议在当前拓扑下能不能被 nps 隧道承载（GRE / 原生 ESP 不能）；
//  2. 生成 accel-pppd / strongSwan 的配置文本与操作步骤。
//
// 接口只计算、不落盘：写 /etc 与重启服务需要 root，交给部署脚本比交给 web 进程安全。

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	// 没给账号时用账号管理里的启用账号，避免接口调用方还得把密码抄一遍
	if len(req.Users) == 0 {
		req.Users = vpn.GetStore().Users(req.Protocol)
	}
	plan, err := vpn.BuildPlan(req)
	if err != nil {
		s.apiFail(http.StatusBadRequest, apiCodeInvalidArgument, err.Error())
		return
	}
	s.apiLog("vpn plan", "protocol=%s transport=%s tunnels=%d", plan.Protocol, plan.Transport, len(plan.Tunnels))
	s.apiOK(http.StatusOK, plan)
}

// vpnAccountView 是账号的对外形状：密码只回长度提示，永不回显
type vpnAccountView struct {
	Id        int    `json:"id"`
	Name      string `json:"name"`
	Protocol  string `json:"protocol,omitempty"`
	Remark    string `json:"remark,omitempty"`
	Disabled  bool   `json:"disabled"`
	CreatedAt int64  `json:"created_at"`
	RxBytes   int64  `json:"rx_bytes"`
	TxBytes   int64  `json:"tx_bytes"`
}

func vpnAccountViews(list []vpn.Account) []vpnAccountView {
	out := make([]vpnAccountView, 0, len(list))
	for _, a := range list {
		out = append(out, vpnAccountView{
			Id: a.Id, Name: a.Name, Protocol: a.Protocol, Remark: a.Remark,
			Disabled: a.Disabled, CreatedAt: a.CreatedAt, RxBytes: a.RxBytes, TxBytes: a.TxBytes,
		})
	}
	return out
}

type vpnAccountCreate struct {
	Name     string `json:"name"`
	Password string `json:"password"`
	Protocol string `json:"protocol,omitempty"`
	Remark   string `json:"remark,omitempty"`
}

// vpnAccountPatch 用指针区分「没传」与「传了零值」
type vpnAccountPatch struct {
	Password *string `json:"password,omitempty"`
	Disabled *bool   `json:"disabled,omitempty"`
}

// VpnAccounts 列出账号
func (s *ApiController) VpnAccounts() {
	if !s.apiGuard(false) {
		return
	}
	s.apiOK(http.StatusOK, map[string]interface{}{"accounts": vpnAccountViews(vpn.GetStore().List())})
}

// CreateVpnAccount 新增账号
func (s *ApiController) CreateVpnAccount() {
	if !s.apiGuard(true) {
		return
	}
	var req vpnAccountCreate
	if err := s.apiBody(&req); err != nil {
		s.apiFail(http.StatusBadRequest, apiCodeInvalidArgument, err.Error())
		return
	}
	acc, err := vpn.GetStore().Add(req.Name, req.Password, req.Protocol, req.Remark)
	if err != nil {
		s.apiFail(http.StatusBadRequest, apiCodeInvalidArgument, err.Error())
		return
	}
	s.apiLog("vpn account created", "id=%d name=%s protocol=%s", acc.Id, acc.Name, acc.Protocol)
	s.apiOK(http.StatusCreated, vpnAccountViews([]vpn.Account{acc})[0])
}

// UpdateVpnAccount 改密码或启停用
func (s *ApiController) UpdateVpnAccount() {
	if !s.apiGuard(true) {
		return
	}
	id, ok := s.apiId()
	if !ok {
		return
	}
	var req vpnAccountPatch
	if err := s.apiBody(&req); err != nil {
		s.apiFail(http.StatusBadRequest, apiCodeInvalidArgument, err.Error())
		return
	}
	store := vpn.GetStore()
	if req.Password != nil {
		if err := store.SetPassword(id, *req.Password); err != nil {
			s.apiFail(http.StatusBadRequest, apiCodeInvalidArgument, err.Error())
			return
		}
	}
	if req.Disabled != nil {
		if err := store.SetDisabled(id, *req.Disabled); err != nil {
			s.apiFail(http.StatusNotFound, apiCodeNotFound, err.Error())
			return
		}
	}
	s.apiLog("vpn account updated", "id=%d", id)
	s.apiOK(http.StatusOK, map[string]interface{}{"accounts": vpnAccountViews(store.List())})
}

// DeleteVpnAccount 删除账号
func (s *ApiController) DeleteVpnAccount() {
	if !s.apiGuard(true) {
		return
	}
	id, ok := s.apiId()
	if !ok {
		return
	}
	if err := vpn.GetStore().Delete(id); err != nil {
		s.apiFail(http.StatusNotFound, apiCodeNotFound, err.Error())
		return
	}
	s.apiLog("vpn account deleted", "id=%d", id)
	s.apiOK(http.StatusOK, map[string]interface{}{"accounts": vpnAccountViews(vpn.GetStore().List())})
}

// VpnSessions 列出在线客户端与流量
func (s *ApiController) VpnSessions() {
	if !s.apiGuard(false) {
		return
	}
	online, rx, tx := vpn.GetSessions().Totals()
	s.apiOK(http.StatusOK, map[string]interface{}{
		"online":   online,
		"rx_bytes": rx,
		"tx_bytes": tx,
		"sessions": vpn.GetSessions().List(),
	})
}

// VpnSessionReport 接收会话上报，由边界机上的记账脚本调用（见 vpn/accounting.go）。
// 这是数据面写入，不受 api_read_only 限制：只读模式管的是「改配置」。
func (s *ApiController) VpnSessionReport() {
	if !s.apiGuard(false) {
		return
	}
	if s.Ctx.Request.Body == nil {
		s.apiFail(http.StatusBadRequest, apiCodeInvalidArgument, "request body is required")
		return
	}
	body, err := io.ReadAll(io.LimitReader(s.Ctx.Request.Body, apiMaxBodyBytes+1))
	if err != nil {
		s.apiFail(http.StatusBadRequest, apiCodeInvalidArgument, "read request body: "+err.Error())
		return
	}
	reports, err := parseSessionReports(body)
	if err != nil {
		s.apiFail(http.StatusBadRequest, apiCodeInvalidArgument, err.Error())
		return
	}
	online := vpn.GetSessions().Report(reports)
	s.apiOK(http.StatusOK, map[string]interface{}{"received": len(reports), "online": online})
}

// parseSessionReports 兼容三种写法：单条对象、对象数组、{"sessions": [...]}。
// 脚本里拼一条对象最省事，批量脚本更愿意用数组，两种都收下。
func parseSessionReports(body []byte) ([]vpn.SessionReport, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, errors.New("request body is required")
	}
	switch trimmed[0] {
	case '[':
		var list []vpn.SessionReport
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return nil, fmt.Errorf("invalid json body: %w", err)
		}
		return list, nil
	case '{':
		var wrapper struct {
			Sessions []vpn.SessionReport `json:"sessions"`
		}
		if err := json.Unmarshal(trimmed, &wrapper); err == nil && wrapper.Sessions != nil {
			return wrapper.Sessions, nil
		}
		var one vpn.SessionReport
		if err := json.Unmarshal(trimmed, &one); err != nil {
			return nil, fmt.Errorf("invalid json body: %w", err)
		}
		return []vpn.SessionReport{one}, nil
	}
	return nil, errors.New("invalid json body: want an object or an array")
}

