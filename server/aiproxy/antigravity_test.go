package aiproxy

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBuildEnvelope(t *testing.T) {
	inner := []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)
	raw, err := buildEnvelope("proj-1", "gemini-3.8-flash-high", inner)
	if err != nil {
		t.Fatalf("buildEnvelope: %v", err)
	}
	var out struct {
		Project   string          `json:"project"`
		RequestId string          `json:"requestId"`
		Request   json.RawMessage `json:"request"`
		Model     string          `json:"model"`
		UserAgent string          `json:"userAgent"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("envelope is not valid JSON: %v", err)
	}
	if out.Project != "proj-1" || out.Model != "gemini-3.8-flash-high" || out.UserAgent != "antigravity" {
		t.Fatalf("unexpected envelope: %+v", out)
	}
	// requestId 的形状是 agent/<16hex><ms><8hex><step>，共 5 段
	parts := strings.Split(out.RequestId, "/")
	if len(parts) != 5 || parts[0] != "agent" || len(parts[1]) != 16 || parts[4] != "0" {
		t.Fatalf("requestId shape is wrong: %q", out.RequestId)
	}
	// request 必须原样带上，不能被改写成裸 body
	if !strings.Contains(string(out.Request), `"parts"`) {
		t.Fatalf("request field lost the gemini payload: %s", string(out.Request))
	}
	// 空 project 要兜底成 default，否则上游直接 400
	raw2, err := buildEnvelope("", "m", inner)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw2), `"project":"default"`) {
		t.Fatalf("empty project was not defaulted: %s", raw2)
	}
	if _, err := buildEnvelope("p", "m", []byte("not json")); err == nil {
		t.Fatal("expected an error for a non-JSON payload")
	}
}

func TestUnwrapAgResponse(t *testing.T) {
	// v1internal 包一层 response
	wrapped := []byte(`{"response":{"candidates":[{"content":{"parts":[{"text":"hi"}]}}]},"traceId":"abc"}`)
	got := string(unwrapAgResponse(wrapped))
	if !strings.HasPrefix(got, `{"candidates"`) {
		t.Fatalf("response layer was not stripped: %s", got)
	}
	// Gemini 官方没有这层，必须原样返回
	plain := []byte(`{"candidates":[{"content":{"parts":[{"text":"hi"}]}}]}`)
	if string(unwrapAgResponse(plain)) != string(plain) {
		t.Fatalf("plain gemini response was modified")
	}
}

func TestParseOAuthInput(t *testing.T) {
	cases := []struct {
		in, code, state string
	}{
		{"4/0AeanS0abc", "4/0AeanS0abc", ""},
		{"http://localhost:14540/oauth-callback?state=st1&code=4%2F0A", "4/0A", "st1"},
		{"code=4/0A&state=st2", "4/0A", "st2"},
		{"  http://localhost:14540/oauth-callback?error=access_denied  ", "", ""},
		{"", "", ""},
	}
	for _, c := range cases {
		code, state := parseOAuthInput(c.in)
		if code != c.code || state != c.state {
			t.Errorf("parseOAuthInput(%q) = (%q,%q), want (%q,%q)", c.in, code, state, c.code, c.state)
		}
	}
}

func testAgManager(t *testing.T) *AgManager {
	t.Helper()
	return NewAgManager(filepath.Join(t.TempDir(), accountsFileName), 0)
}

func TestAgResolveModel(t *testing.T) {
	m := testAgManager(t)
	if got := m.ResolveModel("gpt-4o"); got != "" {
		t.Fatalf("no account should resolve nothing, got %q", got)
	}
	m.accounts = []*AgAccount{{
		Id: "a1", Email: "a@example.com", RefreshToken: "rt",
		Models: []string{"gemini-3.1-pro-high", "gemini-3.8-flash-high"},
	}}
	if got := m.ResolveModel("gemini-3.8-flash-high"); got != "gemini-3.8-flash-high" {
		t.Fatalf("exact model mismatch: %q", got)
	}
	// 写死别家名字的客户端要落到一个 flash 档，而不是报模型不存在
	if got := m.ResolveModel("gpt-4o"); got != "gemini-3.8-flash-high" {
		t.Fatalf("gpt-4o should fall back to the flash model, got %q", got)
	}
	// claude-* 透传，让上游说清楚有没有
	if got := m.ResolveModel("claude-sonnet-4-5"); got != "claude-sonnet-4-5" {
		t.Fatalf("claude model should pass through, got %q", got)
	}
	// 空模型名落到第一个可用模型
	if got := m.ResolveModel(""); got != "gemini-3.8-flash-high" {
		t.Fatalf("empty model should use the default flash model, got %q", got)
	}
}

func TestAgAccountPersistAndBOM(t *testing.T) {
	path := filepath.Join(t.TempDir(), accountsFileName)
	m := NewAgManager(path, 0)
	m.accounts = []*AgAccount{{
		Id: "a1", Email: "a@example.com", RefreshToken: "rt-1",
		ProjectId: "proj-1", AddedAt: time.Now(),
	}}
	if err := m.persist(); err != nil {
		t.Fatalf("persist: %v", err)
	}
	// 落盘权限必须是 0600：文件里有 refresh_token。
	// Windows 上 Go 的 perm 参数不生效，这条只在类 Unix 上有意义。
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err == nil && info.Mode().Perm()&0077 != 0 {
			t.Fatalf("account file permissions are too open: %v", info.Mode().Perm())
		}
	}
	// 记事本改过的文件会带 BOM，读的时候不能把整张表丢掉
	raw, _ := os.ReadFile(path)
	if err := os.WriteFile(path, append([]byte{0xEF, 0xBB, 0xBF}, raw...), 0600); err != nil {
		t.Fatal(err)
	}
	again := NewAgManager(path, 0)
	if len(again.Accounts()) != 1 || again.Accounts()[0].Email != "a@example.com" {
		t.Fatalf("account was lost after reload: %+v", again.Accounts())
	}
	// 页面视图不能带 refresh_token
	view := again.Accounts()[0]
	if view.ProjectId != "proj-1" || view.Email != "a@example.com" {
		t.Fatalf("unexpected view: %+v", view)
	}
	if err := again.Remove("a@example.com"); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if len(NewAgManager(path, 0).Accounts()) != 0 {
		t.Fatal("removed account is still on disk")
	}
}

// fakeGoogle 起一个假的上游：token、userinfo、loadCodeAssist、fetchAvailableModels 都在这里
func fakeGoogle(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/token"):
			body, _ := io.ReadAll(r.Body)
			if strings.Contains(string(body), "grant_type=refresh_token") {
				_, _ = io.WriteString(w, `{"access_token":"at-refreshed","expires_in":3600}`)
				return
			}
			if !strings.Contains(string(body), "code=4%2F0A") {
				_, _ = io.WriteString(w, `{"error":"invalid_grant","error_description":"bad code"}`)
				return
			}
			_, _ = io.WriteString(w, `{"access_token":"at-1","expires_in":3600,"refresh_token":"rt-1","token_type":"Bearer"}`)
		case strings.HasSuffix(r.URL.Path, "/userinfo"):
			_, _ = io.WriteString(w, `{"email":"someone@gmail.com"}`)
		case strings.HasSuffix(r.URL.Path, ":loadCodeAssist"):
			_, _ = io.WriteString(w, `{"cloudaicompanionProject":"proj-9","paidTier":{"id":"g1-pro-tier"}}`)
		case strings.HasSuffix(r.URL.Path, ":fetchAvailableModels"):
			_, _ = io.WriteString(w, `{"models":[{"id":"gemini-3.8-flash-high"},{"id":"gemini-3.1-pro-high"}]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

func withFakeGoogle(t *testing.T) *httptest.Server {
	t.Helper()
	srv := fakeGoogle(t)
	oldToken, oldUser, oldBase, oldFallback := agTokenURL, agUserInfoURL, agBaseURL, agFallbackBaseURL
	agTokenURL = srv.URL + "/token"
	agUserInfoURL = srv.URL + "/userinfo"
	agBaseURL = srv.URL
	agFallbackBaseURL = srv.URL
	t.Cleanup(func() {
		agTokenURL, agUserInfoURL, agBaseURL, agFallbackBaseURL = oldToken, oldUser, oldBase, oldFallback
		srv.Close()
	})
	return srv
}

func TestAgCompleteLogin(t *testing.T) {
	withFakeGoogle(t)
	m := testAgManager(t)
	acc, err := m.CompleteLogin("http://localhost:14540/oauth-callback?code=4%2F0A&state=abc")
	if err != nil {
		t.Fatalf("CompleteLogin: %v", err)
	}
	if acc.Email != "someone@gmail.com" || acc.ProjectId != "proj-9" || acc.Tier != "g1-pro-tier" {
		t.Fatalf("unexpected account: %+v", acc)
	}
	if len(acc.Models) != 2 || acc.RefreshToken != "rt-1" {
		t.Fatalf("models or refresh token missing: %+v", acc)
	}
	if !m.Ready() {
		t.Fatal("manager should be ready after a login")
	}
	// 同一个邮箱重复登录必须替换而不是追加，否则列表里会堆一串失效条目
	if _, err := m.CompleteLogin("4/0A"); err != nil {
		t.Fatalf("second login: %v", err)
	}
	if n := len(m.Accounts()); n != 1 {
		t.Fatalf("re-login duplicated the account: %d entries", n)
	}
	if got := m.Models(); len(got) != 2 {
		t.Fatalf("models union: %v", got)
	}
	// 没登录过的时候再来一次错误授权码，要给出可读的原因
	if _, err := m.CompleteLogin("bad-code"); err == nil {
		t.Fatal("expected an error for a bad code")
	}
}

func TestAgCompleteLoginWithoutRefreshToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/token"):
			_, _ = io.WriteString(w, `{"access_token":"at-1","expires_in":3600}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	old := agTokenURL
	agTokenURL = srv.URL + "/token"
	defer func() { agTokenURL = old }()

	m := testAgManager(t)
	_, err := m.CompleteLogin("code-123")
	if err == nil || !strings.Contains(err.Error(), "refresh_token") {
		t.Fatalf("missing refresh_token must be reported, got %v", err)
	}
}

func TestAgCallSendsEnvelopeAndUnwraps(t *testing.T) {
	var seen struct {
		Auth string
		UA   string
		Body map[string]json.RawMessage
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Auth = r.Header.Get("Authorization")
		seen.UA = r.Header.Get("User-Agent")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &seen.Body)
		_, _ = io.WriteString(w, "data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"hi\"}]}}]}}\n\n")
	}))
	defer srv.Close()
	oldBase, oldFallback := agBaseURL, agFallbackBaseURL
	agBaseURL, agFallbackBaseURL = srv.URL, srv.URL
	defer func() { agBaseURL, agFallbackBaseURL = oldBase, oldFallback }()

	m := testAgManager(t)
	m.accounts = []*AgAccount{{
		Id: "a1", Email: "a@example.com", RefreshToken: "rt",
		AccessToken: "at-1", Expiry: time.Now().Add(time.Hour), ProjectId: "proj-1",
	}}
	resp, err := m.Call(context.Background(), "gemini-3.8-flash-high",
		[]byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`), true)
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)

	if seen.Auth != "Bearer at-1" {
		t.Fatalf("authorization header: %q", seen.Auth)
	}
	if !strings.HasPrefix(seen.UA, "antigravity/hub/") {
		t.Fatalf("user agent must look like the official client: %q", seen.UA)
	}
	if string(seen.Body["project"]) != `"proj-1"` || string(seen.Body["model"]) != `"gemini-3.8-flash-high"` {
		t.Fatalf("envelope fields: %+v", seen.Body)
	}
	if !strings.Contains(string(body), `"candidates"`) {
		t.Fatalf("stream body was not produced: %s", body)
	}
}

func TestAgCallRefreshesOnUnauthorized(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/token") {
			_, _ = io.WriteString(w, `{"access_token":"at-new","expires_in":3600}`)
			return
		}
		calls++
		if r.Header.Get("Authorization") != "Bearer at-new" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":{"message":"expired"}}`)
			return
		}
		_, _ = io.WriteString(w, `{"response":{"candidates":[{"content":{"parts":[{"text":"ok"}]}}]}}`)
	}))
	defer srv.Close()
	oldBase, oldFallback, oldToken := agBaseURL, agFallbackBaseURL, agTokenURL
	agBaseURL, agFallbackBaseURL, agTokenURL = srv.URL, srv.URL, srv.URL+"/token"
	defer func() { agBaseURL, agFallbackBaseURL, agTokenURL = oldBase, oldFallback, oldToken }()

	m := testAgManager(t)
	m.accounts = []*AgAccount{{
		Id: "a1", Email: "a@example.com", RefreshToken: "rt",
		AccessToken: "at-stale", Expiry: time.Now().Add(time.Hour), ProjectId: "proj-1",
	}}
	resp, err := m.Call(context.Background(), "m", []byte(`{"contents":[]}`), false)
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected a 200 after refresh, got %d", resp.StatusCode)
	}
	if calls != 2 {
		t.Fatalf("expected exactly one retry after the 401, got %d upstream calls", calls)
	}
	if m.accounts[0].AccessToken != "at-new" {
		t.Fatalf("refreshed token was not written back: %q", m.accounts[0].AccessToken)
	}
}

func TestAgCallWithoutAccount(t *testing.T) {
	m := testAgManager(t)
	if _, err := m.Call(context.Background(), "m", []byte(`{}`), false); err != errAgNoAccount {
		t.Fatalf("expected errAgNoAccount, got %v", err)
	}
}

// 真实响应的 models 是以模型 id 为键的对象、不是数组；
// 旧实现按数组解，整份清单永远是空 —— 这就是「获取不到可用模型」的根因。
func TestParseAvailableModelsObjectShape(t *testing.T) {
	raw := []byte(`{
	  "models": {
	    "gemini-3.8-flash-high": {"displayName":"Gemini 3.8 Flash","recommended":true},
	    "gemini-3.1-pro-high": {"displayName":"Gemini 3.1 Pro"},
	    "claude-opus-5-5": {"displayName":"Claude Opus"},
	    "gemini-2.0-flash": {"disabled":true},
	    "gemini-old-1.0": {}
	  },
	  "agentModelSorts": [
	    {"displayName":"Recommended","groups":[{"modelIds":["gemini-3.8-flash-high","claude-opus-5-5"]}]}
	  ],
	  "imageGenerationModelIds": ["gemini-3.1-flash-image"],
	  "tieredModelIds": {"flash":["gemini-3.5-flash-lite"]},
	  "deprecatedModelIds": {"gemini-old-1.0":{"newModelId":"gemini-3.8-flash-high"}}
	}`)
	list, err := parseAvailableModels(raw)
	if err != nil {
		t.Fatalf("parseAvailableModels: %v", err)
	}
	want := map[string]bool{
		"gemini-3.8-flash-high":  true,
		"claude-opus-5-5":        true,
		"gemini-3.1-flash-image": true,
		"gemini-3.5-flash-lite":  true,
	}
	if len(list) != len(want) {
		t.Fatalf("available set = %v", list)
	}
	for _, id := range list {
		if !want[id] {
			t.Fatalf("unexpected model in available set: %s (list=%v)", id, list)
		}
	}
}

// 没有排序信息时退回 models 的键，disabled 的仍要剔除
func TestParseAvailableModelsFallsBackToKeys(t *testing.T) {
	raw := []byte(`{"models":{"gemini-3.8-flash":{"displayName":"F"},"gemini-3.1-pro":{"displayName":"P"},"gemini-x":{"disabled":true}}}`)
	list, err := parseAvailableModels(raw)
	if err != nil {
		t.Fatalf("parseAvailableModels: %v", err)
	}
	if len(list) != 2 || list[0] != "gemini-3.1-pro" || list[1] != "gemini-3.8-flash" {
		t.Fatalf("fallback list = %v", list)
	}
}

// 数组形态（测试与个别版本）也要能解，不能因为对象解失败就整份丢掉
func TestParseAvailableModelsArrayShape(t *testing.T) {
	raw := []byte(`{"models":[{"id":"gemini-3.8-flash-high"},{"id":"gemini-3.1-pro-high"}]}`)
	list, err := parseAvailableModels(raw)
	if err != nil || len(list) != 2 {
		t.Fatalf("array shape list = %v, err = %v", list, err)
	}
}

// 登录时拉不到清单要留下原因，并且 EnsureModels 在冷却期内不重复打上游
func TestAgRefreshModelsRecordsErrorAndCools(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/token"):
			_, _ = io.WriteString(w, `{"access_token":"at-1","expires_in":3600}`)
		case strings.HasSuffix(r.URL.Path, ":fetchAvailableModels"):
			hits++
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"error":{"message":"User location is not supported"}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	oldBase, oldFallback, oldToken := agBaseURL, agFallbackBaseURL, agTokenURL
	agBaseURL, agFallbackBaseURL, agTokenURL = srv.URL, srv.URL, srv.URL+"/token"
	defer func() { agBaseURL, agFallbackBaseURL, agTokenURL = oldBase, oldFallback, oldToken }()

	m := testAgManager(t)
	m.accounts = []*AgAccount{{
		Id: "a1", Email: "a@example.com", RefreshToken: "rt",
		AccessToken: "at-1", Expiry: time.Now().Add(time.Hour), ProjectId: "proj-1",
	}}
	if _, err := m.EnsureModels(); err == nil {
		t.Fatal("a 403 from fetchAvailableModels must be reported")
	}
	if m.ModelsError() == "" || !strings.Contains(m.ModelsError(), "403") {
		t.Fatalf("modelsErr = %q", m.ModelsError())
	}
	first := hits
	if _, err := m.EnsureModels(); err == nil {
		t.Fatal("second EnsureModels must still report the cached error")
	}
	if hits != first {
		t.Fatalf("EnsureModels hit upstream again inside the cooldown: %d -> %d", first, hits)
	}
	// 手动刷新必须绕过冷却
	if _, err := m.RefreshModels(); err == nil {
		t.Fatal("RefreshModels must retry and still fail")
	}
	if hits <= first {
		t.Fatalf("RefreshModels did not retry upstream: hits = %d", hits)
	}
}

// 刷新成功后清单要落盘，进程重启不用再拉一次
func TestAgRefreshModelsPersists(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/token"):
			_, _ = io.WriteString(w, `{"access_token":"at-1","expires_in":3600}`)
		case strings.HasSuffix(r.URL.Path, ":fetchAvailableModels"):
			_, _ = io.WriteString(w, `{"models":{"gemini-3.8-flash-high":{}},"agentModelSorts":[{"groups":[{"modelIds":["gemini-3.8-flash-high"]}]}]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	oldBase, oldFallback, oldToken := agBaseURL, agFallbackBaseURL, agTokenURL
	agBaseURL, agFallbackBaseURL, agTokenURL = srv.URL, srv.URL, srv.URL+"/token"
	defer func() { agBaseURL, agFallbackBaseURL, agTokenURL = oldBase, oldFallback, oldToken }()

	m := testAgManager(t)
	m.accounts = []*AgAccount{{
		Id: "a1", Email: "a@example.com", RefreshToken: "rt",
		AccessToken: "at-1", Expiry: time.Now().Add(time.Hour), ProjectId: "proj-1",
	}}
	list, err := m.RefreshModels()
	if err != nil || len(list) != 1 {
		t.Fatalf("RefreshModels = %v, err = %v", list, err)
	}
	reloaded := NewAgManager(m.path, 0)
	if got := reloaded.Models(); len(got) != 1 || got[0] != "gemini-3.8-flash-high" {
		t.Fatalf("models not persisted: %v", got)
	}
}

// 账号登录状态：正常 / 令牌待刷新 / 缺 project
func TestAgAccountStatus(t *testing.T) {
	m := testAgManager(t)
	now := time.Now()
	m.accounts = []*AgAccount{
		{Id: "a1", Email: "ok@example.com", RefreshToken: "rt", AccessToken: "at", Expiry: now.Add(time.Hour), ProjectId: "p1", Models: []string{"m1"}},
		{Id: "a2", Email: "stale@example.com", RefreshToken: "rt", AccessToken: "at", Expiry: now.Add(-time.Hour), ProjectId: "p2"},
		{Id: "a3", Email: "noproj@example.com", RefreshToken: "rt", AccessToken: "at", Expiry: now.Add(time.Hour)},
	}
	views := m.Accounts()
	if views[0].Status != "ok" || views[1].Status != "refresh" || views[2].Status != "incomplete" {
		t.Fatalf("statuses = %q %q %q", views[0].Status, views[1].Status, views[2].Status)
	}
	if views[2].StatusHint == "" {
		t.Fatal("incomplete account must carry a hint")
	}
	st := m.Status()
	if !st.Ready || st.Accounts != 3 || st.Usable != 2 || st.Models != 1 {
		t.Fatalf("summary = %+v", st)
	}
}

// 空表时的状态不能谎报可用
func TestAgStatusWithoutAccount(t *testing.T) {
	m := testAgManager(t)
	st := m.Status()
	if st.Ready || st.Accounts != 0 || st.Usable != 0 || st.Models != 0 {
		t.Fatalf("empty summary = %+v", st)
	}
}

// 真实场景：上游回 403 {"error":{"message":"Verify your account to continue."}}。
// 这时刷新令牌救不回来，必须换下一个账号，并且把被拒的账号标出来，
// 否则每个请求都要先白撞一次。
func TestAgCallFailsOverToNextAccount(t *testing.T) {
	var mu sync.Mutex
	calls := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		mu.Lock()
		calls[auth]++
		mu.Unlock()
		if auth == "Bearer at-bad" {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"error":{"message":"Verify your account to continue.","type":"authentication_error"}}`)
			return
		}
		_, _ = io.WriteString(w, `{"response":{"candidates":[{"content":{"parts":[{"text":"ok"}]}}]}}`)
	}))
	defer srv.Close()
	oldBase, oldFallback := agBaseURL, agFallbackBaseURL
	agBaseURL, agFallbackBaseURL = srv.URL, srv.URL
	defer func() { agBaseURL, agFallbackBaseURL = oldBase, oldFallback }()

	m := testAgManager(t)
	m.accounts = []*AgAccount{
		{Id: "a1", Email: "bad@example.com", RefreshToken: "rt-1", AccessToken: "at-bad", Expiry: time.Now().Add(time.Hour), ProjectId: "proj-1"},
		{Id: "a2", Email: "good@example.com", RefreshToken: "rt-2", AccessToken: "at-good", Expiry: time.Now().Add(time.Hour), ProjectId: "proj-1"},
	}
	resp, err := m.Call(context.Background(), "m", []byte(`{"contents":[]}`), false)
	if err != nil {
		t.Fatalf("Call should fail over to the second account: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from the second account, got %d", resp.StatusCode)
	}
	if !m.accounts[0].Blocked || !strings.Contains(m.accounts[0].BlockedHint, "verification") {
		t.Fatalf("rejected account was not marked: blocked=%v hint=%q", m.accounts[0].Blocked, m.accounts[0].BlockedHint)
	}
	if m.accounts[1].Blocked {
		t.Fatalf("healthy account must not be marked: %+v", m.accounts[1])
	}

	// 第二次请求：被拒的账号不该再被拿来试
	resp2, err := m.Call(context.Background(), "m", []byte(`{"contents":[]}`), false)
	if err != nil {
		t.Fatalf("second call: %v", err)
	}
	resp2.Body.Close()
	mu.Lock()
	badCalls := calls["Bearer at-bad"]
	goodCalls := calls["Bearer at-good"]
	mu.Unlock()
	if badCalls != 1 {
		t.Fatalf("rejected account was retried %d times, want 1", badCalls)
	}
	if goodCalls != 2 {
		t.Fatalf("healthy account served %d calls, want 2", goodCalls)
	}

	// 页面与状态条要能看出有一个账号被拒
	for _, a := range m.Accounts() {
		if a.Email == "bad@example.com" && a.Status != "blocked" {
			t.Fatalf("view status = %q, want blocked", a.Status)
		}
	}
	if st := m.Status(); st.Blocked != 1 || st.Usable != 1 {
		t.Fatalf("summary should count blocked separately: %+v", st)
	}

	// 冷却期内提前点「重新检查账号」立刻恢复
	if n := m.ResetBlocked(); n != 1 {
		t.Fatalf("ResetBlocked = %d, want 1", n)
	}
	if m.accounts[0].Blocked {
		t.Fatal("ResetBlocked should clear the flag")
	}
}

// 所有账号都被拒时，报出来的必须是「账号被 Google 拒了」而不是上游那句 403，
// 否则客户端会把它显示成「API Key 无效」。
func TestAgCallAllAccountsBlocked(t *testing.T) {
	var mu sync.Mutex
	upstream := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		upstream++
		mu.Unlock()
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"error":{"message":"Verify your account to continue.","type":"authentication_error"}}`)
	}))
	defer srv.Close()
	oldBase, oldFallback := agBaseURL, agFallbackBaseURL
	agBaseURL, agFallbackBaseURL = srv.URL, srv.URL
	defer func() { agBaseURL, agFallbackBaseURL = oldBase, oldFallback }()

	m := testAgManager(t)
	m.accounts = []*AgAccount{{
		Id: "a1", Email: "bad@example.com", RefreshToken: "rt-1",
		AccessToken: "at-1", Expiry: time.Now().Add(time.Hour), ProjectId: "proj-1",
	}}
	resp, err := m.Call(context.Background(), "m", []byte(`{"contents":[]}`), false)
	if resp != nil {
		resp.Body.Close()
		t.Fatal("a blocked account must not hand the raw 403 back to the caller")
	}
	var be *agBlockedError
	if !errors.As(err, &be) {
		t.Fatalf("expected agBlockedError, got %v", err)
	}
	if be.Email != "bad@example.com" || !strings.Contains(err.Error(), "verification") {
		t.Fatalf("error should name the account and the reason: %v", err)
	}

	// 第二次：直接报同样的原因，不再打上游
	_, err = m.Call(context.Background(), "m", []byte(`{"contents":[]}`), false)
	if !errors.As(err, &be) {
		t.Fatalf("second call should report the blocked account again, got %v", err)
	}
	mu.Lock()
	n := upstream
	mu.Unlock()
	if n != 1 {
		t.Fatalf("blocked account was sent %d requests, want 1", n)
	}
}
