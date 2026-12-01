package crypt

import (
	"bytes"
	"encoding/hex"
	"testing"
)

var testKey = []byte("1234567890abcdef")

func TestAesRandomIVRoundTrip(t *testing.T) {
	plain := []byte("auth_key_for_nps")
	iv, ct, err := AesEncryptRandomIV(plain, testKey)
	if err != nil {
		t.Fatal(err)
	}
	if len(iv) != 16 {
		t.Fatalf("iv length = %d, want 16", len(iv))
	}
	got, err := AesDecryptWithIV(ct, iv, testKey)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("decrypted = %q, want %q", got, plain)
	}
}

// 固定 IV 时同一明文永远同一密文，随机 IV 必须每次不同
func TestAesRandomIVChangesCiphertext(t *testing.T) {
	plain := []byte("same-auth-key")
	_, ct1, err := AesEncryptRandomIV(plain, testKey)
	if err != nil {
		t.Fatal(err)
	}
	_, ct2, err := AesEncryptRandomIV(plain, testKey)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(ct1, ct2) {
		t.Fatal("two encryptions of the same plaintext produced identical ciphertext")
	}
}

func TestAesDecryptWrongKey(t *testing.T) {
	iv, ct, err := AesEncryptRandomIV([]byte("secret"), testKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AesDecryptWithIV(ct, iv, []byte("fedcba0987654321")); err == nil {
		t.Fatal("decrypt with a wrong key must fail on padding check")
	}
}

// CryptBlocks 在长度不是块大小整数倍时会 panic，必须提前挡住
func TestAesDecryptRejectsBadLength(t *testing.T) {
	for _, n := range []int{0, 7, 17} {
		if _, err := AesDecrypt(make([]byte, n), testKey); err == nil {
			t.Errorf("AesDecrypt(%d bytes) must fail", n)
		}
		iv := make([]byte, 16)
		if _, err := AesDecryptWithIV(make([]byte, n), iv, testKey); err == nil {
			t.Errorf("AesDecryptWithIV(%d bytes) must fail", n)
		}
	}
}

func TestAesDecryptRejectsBadIV(t *testing.T) {
	_, ct, err := AesEncryptRandomIV([]byte("x"), testKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AesDecryptWithIV(ct, []byte("short"), testKey); err == nil {
		t.Fatal("iv of the wrong length must be rejected")
	}
}

func TestPKCS5UnPaddingRejectsInvalid(t *testing.T) {
	cases := map[string][]byte{
		"empty":           {},
		"zero padding":    append(make([]byte, 15), 0),
		"padding too big": append(make([]byte, 15), 17),
		"padding > len":   {16},
		"mismatch bytes":  append(make([]byte, 13), 2, 2, 3),
	}
	for name, data := range cases {
		if err, _ := PKCS5UnPadding(data); err == nil {
			t.Errorf("%s: PKCS5UnPadding must return an error", name)
		}
	}
	err, out := PKCS5UnPadding([]byte("abc\x01"))
	if err != nil {
		t.Fatalf("valid padding rejected: %v", err)
	}
	if string(out) != "abc" {
		t.Fatalf("unpadded = %q, want abc", out)
	}
}

// 只保留兼容用的 AesEncrypt：IV 固定等于密钥，同一明文密文固定
func TestAesEncryptLegacyStillWorks(t *testing.T) {
	ct1, err := AesEncrypt([]byte("legacy"), testKey)
	if err != nil {
		t.Fatal(err)
	}
	ct2, err := AesEncrypt([]byte("legacy"), testKey)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(ct1, ct2) {
		t.Fatal("legacy AesEncrypt is expected to be deterministic")
	}
	got, err := AesDecrypt(ct1, testKey)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "legacy" {
		t.Fatalf("decrypted = %q, want legacy", got)
	}
}

// 文档给出的 hex 明文/密文示例要保持可解析
func TestHexRoundTrip(t *testing.T) {
	iv, ct, err := AesEncryptRandomIV([]byte("authkey"), testKey)
	if err != nil {
		t.Fatal(err)
	}
	rawIV, err := hex.DecodeString(hex.EncodeToString(iv))
	if err != nil {
		t.Fatal(err)
	}
	rawCT, err := hex.DecodeString(hex.EncodeToString(ct))
	if err != nil {
		t.Fatal(err)
	}
	got, err := AesDecryptWithIV(rawCT, rawIV, testKey)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "authkey" {
		t.Fatalf("decrypted = %q, want authkey", got)
	}
}
