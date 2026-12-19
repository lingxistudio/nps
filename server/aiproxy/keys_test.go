package aiproxy

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

func testKeyManager(t *testing.T) *KeyManager {
	t.Helper()
	return NewKeyManager(filepath.Join(t.TempDir(), keysFileName))
}

// 新增、停用、删除、重启后还在
func TestKeyManagerLifecycle(t *testing.T) {
	path := filepath.Join(t.TempDir(), keysFileName)
	km := NewKeyManager(path)
	view, secret, err := km.Add("cursor", "")
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if !strings.HasPrefix(secret, "sk-") || len(secret) < keyMinLen {
		t.Fatalf("generated key looks wrong: %q", secret)
	}
	if view.Masked == secret || strings.Contains(view.Masked, secret) {
		t.Fatalf("page view must not contain the plaintext key: %+v", view)
	}
	if !km.Verify(secret) {
		t.Fatal("new key should verify")
	}

	// 停用后立刻失效
	if err := km.SetEnabled(view.Id, false); err != nil {
		t.Fatalf("SetEnabled: %v", err)
	}
	if km.Verify(secret) {
		t.Fatal("disabled key must not verify")
	}
	if km.HasEnabled() {
		t.Fatal("HasEnabled should be false after disabling the only key")
	}

	// 重新载入：key、状态都还在
	again := NewKeyManager(path)
	if again.Count() != 1 {
		t.Fatalf("reload count = %d, want 1", again.Count())
	}
	if again.Verify(secret) {
		t.Fatal("reloaded key should still be disabled")
	}
	if err := again.SetEnabled(view.Id, true); err != nil {
		t.Fatalf("re-enable: %v", err)
	}
	if !again.Verify(secret) {
		t.Fatal("re-enabled key should verify")
	}
	if err := again.Remove(view.Id); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if NewKeyManager(path).Count() != 0 {
		t.Fatal("removed key is still on disk")
	}
}

func TestKeyManagerValidation(t *testing.T) {
	km := testKeyManager(t)
	if _, _, err := km.Add("", ""); err == nil {
		t.Fatal("empty name must be refused")
	}
	if _, _, err := km.Add("a", "short"); err == nil {
		t.Fatal("short key must be refused")
	}
	if _, _, err := km.Add("a", "has space 1234567890"); err == nil {
		t.Fatal("key with spaces must be refused")
	}
	if _, _, err := km.Add("cursor", ""); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if _, _, err := km.Add("cursor", ""); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("duplicate name must be refused, got %v", err)
	}
}

// Touch 记调用次数；次数只在内存里累加，节流落盘
func TestKeyManagerTouch(t *testing.T) {
	km := testKeyManager(t)
	_, secret, err := km.Add("cursor", "")
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	km.Touch(secret)
	km.Touch(secret)
	km.Touch("not-a-key")
	list := km.List()
	if len(list) != 1 || list[0].Requests != 2 {
		t.Fatalf("request counter = %+v", list)
	}
	if list[0].LastUsed == "" {
		t.Fatal("last used was not recorded")
	}
	// 落盘后重启还能看到次数（最后一次写入可能被节流跳过，这里只要求不丢 key）
	if NewKeyManager(km.path).Count() != 1 {
		t.Fatal("key table lost after reload")
	}
}

// 多把 key：任一把有效即放行；停用其中一把不影响另一把；共享令牌仍然可用。
func TestProxyMultiKeyAuth(t *testing.T) {
	p, _ := newTestProxy(t)
	km := testKeyManager(t)
	p.keys = km

	first, secretOne, err := km.Add("cursor", "")
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	_, secretTwo, err := km.Add("friend", "")
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	body := `{"messages":[{"role":"user","content":"hi"}]}`

	if rec := doRequest(p, http.MethodPost, "/v1/chat/completions", body, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no key should be 401, got %d", rec.Code)
	}
	if rec := doRequest(p, http.MethodPost, "/v1/chat/completions", body,
		map[string]string{"Authorization": "Bearer sk-not-a-real-key-0123456789"}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unknown key should be 401, got %d", rec.Code)
	}

	// 两把 key 都能用，Bearer 与 x-api-key 两种写法都认
	rec := doRequest(p, http.MethodPost, "/v1/chat/completions", body, map[string]string{"Authorization": "Bearer " + secretOne})
	if rec.Code != http.StatusOK {
		t.Fatalf("first key should be 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	rec = doRequest(p, http.MethodPost, "/v1/chat/completions", body, map[string]string{"x-api-key": secretTwo})
	if rec.Code != http.StatusOK {
		t.Fatalf("second key via x-api-key should be 200, got %d", rec.Code)
	}
	// 调用次数记在各自的 key 上
	for _, k := range km.List() {
		if k.Requests != 1 {
			t.Fatalf("per-key request counter wrong: %+v", k)
		}
	}

	// 停用第一把：它立刻 401，第二把照常
	if err := km.SetEnabled(first.Id, false); err != nil {
		t.Fatalf("SetEnabled: %v", err)
	}
	if rec := doRequest(p, http.MethodPost, "/v1/chat/completions", body,
		map[string]string{"Authorization": "Bearer " + secretOne}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("disabled key should be 401, got %d", rec.Code)
	}
	if rec := doRequest(p, http.MethodPost, "/v1/chat/completions", body,
		map[string]string{"Authorization": "Bearer " + secretTwo}); rec.Code != http.StatusOK {
		t.Fatalf("other key should still work, got %d", rec.Code)
	}

	// 共享令牌 ai_proxy_token 与多 key 并存
	p.UpdateAuth(p.cfg.Key, "shared-token", "")
	if rec := doRequest(p, http.MethodPost, "/v1/chat/completions", body,
		map[string]string{"Authorization": "Bearer shared-token"}); rec.Code != http.StatusOK {
		t.Fatalf("shared token should still work, got %d", rec.Code)
	}
	// 全部停用后，共享令牌是唯一凭据：带它 200、不带 401
	if err := km.SetEnabled(keyIdByName(km, "friend"), false); err != nil {
		t.Fatalf("disable second: %v", err)
	}
	if rec := doRequest(p, http.MethodPost, "/v1/chat/completions", body, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("shared token must still be required, got %d", rec.Code)
	}
	if rec := doRequest(p, http.MethodPost, "/v1/chat/completions", body,
		map[string]string{"Authorization": "Bearer shared-token"}); rec.Code != http.StatusOK {
		t.Fatalf("shared token should be accepted, got %d", rec.Code)
	}
}

// 页面列表要能区分启用与停用，并带上调用次数
func TestKeyListViewFields(t *testing.T) {
	km := testKeyManager(t)
	view, secret, _ := km.Add("cursor", "")
	km.Touch(secret)
	km.SetEnabled(view.Id, false)
	raw, err := json.Marshal(km.List())
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back []map[string]interface{}
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(back) != 1 {
		t.Fatalf("list = %+v", back)
	}
	if back[0]["enabled"] != false || back[0]["name"] != "cursor" {
		t.Fatalf("view fields: %+v", back[0])
	}
	if strings.Contains(string(raw), secret) {
		t.Fatal("list must not leak the plaintext key")
	}
}

func keyIdByName(km *KeyManager, name string) string {
	for _, k := range km.List() {
		if k.Name == name {
			return k.Id
		}
	}
	return ""
}
