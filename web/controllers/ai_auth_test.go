package controllers

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeAllowIP(t *testing.T) {
	cases := map[string]string{
		"127.0.0.1, 10.0.0.0/8": "127.0.0.1,10.0.0.0/8",
		" 127.0.0.1 ":           "127.0.0.1",
		"":                      "",
		",,,":                   "",
	}
	for in, want := range cases {
		if got := normalizeAllowIP(in); got != want {
			t.Fatalf("normalizeAllowIP(%q) = %q, want %q", in, got, want)
		}
	}
}

// 输入框留空表示不改，勾了清除才写空：否则管理员只想改白名单就会顺手清掉 key
func TestKeepOrSet(t *testing.T) {
	if got := keepOrSet("", false, "old-key"); got != "old-key" {
		t.Fatalf("blank input must keep the current value, got %q", got)
	}
	if got := keepOrSet("new-key", false, "old-key"); got != "new-key" {
		t.Fatalf("new input must win, got %q", got)
	}
	if got := keepOrSet("new-key", true, "old-key"); got != "" {
		t.Fatalf("clear checkbox must win over everything, got %q", got)
	}
	if got := keepOrSet("", true, "old-key"); got != "" {
		t.Fatalf("clear with blank input must empty the value, got %q", got)
	}
}

// 只挡配置注入：换行与等号会破坏 nps.conf 的行结构
func TestValidateAiAuthValue(t *testing.T) {
	if err := validateAiAuthValue("ai_proxy_key", "AIzaSyA-1234_abcd"); err != nil {
		t.Fatalf("normal key rejected: %v", err)
	}
	if err := validateAiAuthValue("ai_proxy_key", ""); err != nil {
		t.Fatalf("empty value must be allowed (means clear): %v", err)
	}
	for _, bad := range []string{"a b", "a=b", "a\nb", "a\rb", strings.Repeat("x", 513)} {
		if err := validateAiAuthValue("ai_proxy_key", bad); err == nil {
			t.Fatalf("bad value accepted: %q", bad)
		}
	}
}

// SaveAuth 的三个键写进 nps.conf 后必须能被原样读回，且不动其它配置项
func TestSaveAuthConfRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nps.conf")
	original := "web_port=8080\nai_proxy_key=old-key\nai_proxy_allow_ip=\nbridge_port=8024\n"
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, kv := range [][2]string{
		{"ai_proxy_key", "new-key"},
		{"ai_proxy_token", "new-token"},
		{"ai_proxy_allow_ip", "127.0.0.1,10.0.0.0/8"},
	} {
		if err := updateConfValue(path, kv[0], kv[1]); err != nil {
			t.Fatalf("updateConfValue(%s): %v", kv[0], err)
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, want := range []string{
		"ai_proxy_key=new-key",
		"ai_proxy_token=new-token",
		"ai_proxy_allow_ip=127.0.0.1,10.0.0.0/8",
		"web_port=8080",
		"bridge_port=8024",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("%q lost after save: %s", want, text)
		}
	}
	if strings.Contains(text, "ai_proxy_key=old-key") {
		t.Fatalf("old key was not replaced: %s", text)
	}
}
