package controllers

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"ehang.io/nps/lib/crypt"
)

func sign(key string, ts int64) string {
	return crypt.Md5(key + strconv.FormatInt(ts, 10))
}

// 回归用例：auth_key 未配置时，签名退化成 md5(时间戳)，
// 服务端时间又能从 /auth/gettime 直接取到，等于任何人都能免登录进后台。
// 修复后未配置 auth_key 必须一律拒绝。
func TestVerifyAuthKeyRejectsEmptyConfig(t *testing.T) {
	ts := time.Now().Unix()
	if verifyAuthKey("", crypt.Md5(strconv.FormatInt(ts, 10)), ts) {
		t.Fatal("empty auth_key must never pass the signature check")
	}
	if verifyAuthKey("", "", ts) {
		t.Fatal("empty auth_key with empty signature must not pass")
	}
}

func TestVerifyAuthKeyAcceptsValidSignature(t *testing.T) {
	ts := time.Now().Unix()
	if !verifyAuthKey("test", sign("test", ts), ts) {
		t.Fatal("a correct signature inside the window must pass")
	}
	// 十六进制大小写不影响校验
	if !verifyAuthKey("test", strings.ToUpper(sign("test", ts)), ts) {
		t.Fatal("uppercase signature must be accepted")
	}
}

func TestVerifyAuthKeyRejectsBadInput(t *testing.T) {
	ts := time.Now().Unix()
	// 改最后一位构造错误签名：直接截断后拼 "0" 在这位本来就是 0 时会造出正确签名，
	// 测试因此有 1/16 的概率误报
	valid := sign("test", ts)
	last := byte('0')
	if valid[len(valid)-1] == '0' {
		last = '1'
	}
	badSig := valid[:len(valid)-1] + string(last)
	cases := map[string]struct {
		key  string
		sig  string
		ts   int64
		want bool
	}{
		"wrong key":        {"test", sign("other", ts), ts, false},
		"wrong signature":  {"test", badSig, ts, false},
		"expired":          {"test", sign("test", ts-21), ts - 21, false},
		"future timestamp": {"test", sign("test", ts+21), ts + 21, false},
		"zero timestamp":   {"test", sign("test", 0), 0, false},
		"empty signature":  {"test", "", ts, false},
	}
	for name, c := range cases {
		if got := verifyAuthKey(c.key, c.sig, c.ts); got != c.want {
			t.Errorf("%s: verifyAuthKey = %v, want %v", name, got, c.want)
		}
	}
}

// 时间戳窗口内应当容忍几秒的时钟偏差
func TestVerifyAuthKeyWindow(t *testing.T) {
	for _, skew := range []int64{-20, -1, 0, 1, 20} {
		ts := time.Now().Unix() + skew
		if !verifyAuthKey("test", sign("test", ts), ts) {
			t.Errorf("skew %d: signature inside the window must pass", skew)
		}
	}
}

func TestAuthKeyAllowedIPDefaultsToLoopback(t *testing.T) {
	if !authKeyAllowedIP("127.0.0.1") {
		t.Error("loopback must be allowed when auth_ip is empty")
	}
	if !authKeyAllowedIP("::1") {
		t.Error("ipv6 loopback must be allowed when auth_ip is empty")
	}
	if authKeyAllowedIP("8.8.8.8") {
		t.Error("public ip must be refused when auth_ip is empty")
	}
	if authKeyAllowedIP("") {
		t.Error("empty source must be refused")
	}
}
