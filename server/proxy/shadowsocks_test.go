package proxy

import (
	"bytes"
	"encoding/hex"
	"io"
	"net"
	"testing"
)

// shadowsocks 隧道必须同时有加密方式与密码，缺一个就不能启动
func TestParseSsCipher(t *testing.T) {
	if _, err := parseSsCipher("", ""); err == nil {
		t.Fatal("empty password should be rejected")
	}
	if _, err := parseSsCipher("rc4-md5", "pass"); err == nil {
		t.Fatal("unsupported method should be rejected")
	}
	c, err := parseSsCipher("aes-128-GCM", "pass")
	if err != nil {
		t.Fatalf("aes-128-gcm should be accepted: %s", err)
	}
	if len(c.key) != 16 || c.saltLen != 16 {
		t.Fatalf("aes-128-gcm key/salt length: got %d/%d, want 16/16", len(c.key), c.saltLen)
	}
	if c, err = parseSsCipher("", "pass"); err != nil || len(c.key) != 32 {
		t.Fatalf("default method should be aes-256-gcm, got %v %d", err, len(c.key))
	}
}

// 主密钥派生结果必须稳定，改密码或改长度都要跟着变
func TestSsEVPBytesToKey(t *testing.T) {
	a := ssEVPBytesToKey("password", 32)
	b := ssEVPBytesToKey("password", 32)
	if !bytes.Equal(a, b) {
		t.Fatal("key derivation is not deterministic")
	}
	if bytes.Equal(a, ssEVPBytesToKey("password2", 32)) {
		t.Fatal("different password must produce different key")
	}
	//EVP_BytesToKey 前 16 字节与 32 字节结果的前半段一致
	if !bytes.Equal(a[:16], ssEVPBytesToKey("password", 16)) {
		t.Fatal("key prefix should match for different lengths")
	}
}

// HKDF 要能区分 salt 与 info，长度不超过两轮 SHA1 时结果长度必须准确
func TestSsSubkey(t *testing.T) {
	key := ssEVPBytesToKey("pass", 32)
	salt := make([]byte, 32)
	if bytes.Equal(ssSubkey(key, salt, 32), ssSubkey(key, []byte("other"), 32)) {
		t.Fatal("different salt must produce different subkey")
	}
	if got := len(ssSubkey(key, salt, 32)); got != 32 {
		t.Fatalf("subkey length: got %d, want 32", got)
	}
	if got := len(ssSubkey(key, salt, 16)); got != 16 {
		t.Fatalf("subkey length: got %d, want 16", got)
	}
}

// 写出去的 chunk 必须能被自己的读端还原，覆盖分块边界
func TestSsChunkRoundTrip(t *testing.T) {
	conf, err := parseSsCipher("aes-256-gcm", "pass")
	if err != nil {
		t.Fatal(err)
	}
	salt := []byte("0123456789abcdef0123456789abcdef")
	wAead, err := newSsAEAD(conf.key, salt)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	writer := newSsChunkWriter(&buf, wAead, salt)

	payload := bytes.Repeat([]byte("nps-shadowsocks!"), ssMaxChunk/8)
	if _, err := writer.Write(payload); err != nil {
		t.Fatal(err)
	}
	raw := buf.Bytes()
	if !bytes.Equal(raw[:conf.saltLen], salt) {
		t.Fatal("first bytes must be the salt")
	}

	rAead, err := newSsAEAD(conf.key, salt)
	if err != nil {
		t.Fatal(err)
	}
	reader := newSsChunkReader(bytes.NewReader(raw[conf.saltLen:]), rAead)
	got, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("read back: %s", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("payload mismatch: got %d bytes, want %d", len(got), len(payload))
	}
}

// 密码不对时必须解不出来，而不是拿到脏数据继续转发
func TestSsChunkWrongPassword(t *testing.T) {
	conf, err := parseSsCipher("aes-128-gcm", "pass")
	if err != nil {
		t.Fatal(err)
	}
	salt := make([]byte, 16)
	aead, err := newSsAEAD(conf.key, salt)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if _, err := newSsChunkWriter(&buf, aead, salt).Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	other, err := parseSsCipher("aes-128-gcm", "wrong")
	if err != nil {
		t.Fatal(err)
	}
	rAead, err := newSsAEAD(other.key, salt)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadAll(newSsChunkReader(&buf, rAead)); err == nil {
		t.Fatal("decrypt with wrong password should fail")
	}
}

// nonce 按小端递增，归零后进位
func TestSsIncreaseNonce(t *testing.T) {
	nonce := make([]byte, 12)
	ssIncreaseNonce(nonce)
	if nonce[0] != 1 {
		t.Fatalf("first byte: got %d, want 1", nonce[0])
	}
	nonce[0] = 0xff
	nonce[1] = 1
	ssIncreaseNonce(nonce)
	if nonce[0] != 0 || nonce[1] != 2 {
		t.Fatalf("carry: got %s, want 0002 in little endian", hex.EncodeToString(nonce[:2]))
	}
}

// 首个 chunk 里的目标地址解析（IPv4 / 域名 / IPv6）
func TestSsReadAddress(t *testing.T) {
	ipv6Req := append(append([]byte{ipV6}, net.ParseIP("::1").To16()...), 0, 22)
	cases := []struct {
		raw  []byte
		want string
	}{
		{[]byte{ipV4, 10, 0, 0, 8, 0, 80}, "10.0.0.8:80"},
		{[]byte{domainName, 9, 'l', 'o', 'c', 'a', 'l', 'h', 'o', 's', 't', 0x1f, 0x90}, "localhost:8080"},
		{ipv6Req, "[::1]:22"},
	}
	for _, c := range cases {
		got, err := ssReadAddress(bytes.NewReader(c.raw))
		if err != nil {
			t.Fatalf("%s: %s", c.want, err)
		}
		if got != c.want {
			t.Fatalf("got %s, want %s", got, c.want)
		}
	}
	if _, err := ssReadAddress(bytes.NewReader([]byte{9, 1, 2})); err == nil {
		t.Fatal("unknown address type should fail")
	}
}

// sosks5 端口同时接受 socks4/4a，USERID 与域名都要按 0x00 截断
func TestReadSocks4String(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	go func() {
		client.Write([]byte("user\x00"))
	}()
	got, err := readSocks4String(server)
	if err != nil {
		t.Fatal(err)
	}
	if got != "user" {
		t.Fatalf("got %q, want %q", got, "user")
	}
}
