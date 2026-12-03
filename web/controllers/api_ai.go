package controllers

// /api/v1/ai：AI 反代的运行状态与最近请求，供脚本 / 监控查询。
// 只读：开启与关闭走 nps.conf，避免一个接口就能把上游 key 换掉。

import (
	"net/http"

	"ehang.io/nps/server/aiproxy"
)

// AiStatus 返回是否启用、监听地址、统计与最近请求
func (s *ApiController) AiStatus() {
	if !s.apiGuard(false) {
		return
	}
	p := aiproxy.Current()
	if p == nil {
		s.apiOK(http.StatusOK, map[string]interface{}{"enabled": false})
		return
	}
	snap := p.Stats().Snapshot()
	s.apiOK(http.StatusOK, map[string]interface{}{
		"enabled":           true,
		"listen":            p.ListenAddr(),
		"upstream":          p.Upstream(),
		"default_model":     p.DefaultModel(),
		"token_required":    p.HasToken(),
		"upstream_key_set":  p.HasKey(),
		"uptime_seconds":    int64(snap.Uptime.Seconds()),
		"total":             snap.Total,
		"failed":            snap.Failed,
		"active":            snap.Active,
		"prompt_tokens":     snap.Prompt,
		"completion_tokens": snap.Completion,
		"models_error":      p.ModelsError(),
		"requests":          aiRows(snap.Recent),
	})
}
