package crypt

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	cryptoRand "crypto/rand"
	"encoding/hex"
	"errors"
	"math/rand"
	"time"
)

// AesEncrypt 用 key 同时充当 IV 做 AES-CBC 加密。
// IV 固定等于密钥时，同一段明文永远得到同一段密文（等价于 ECB），
// 攻击者能靠比对密文判断密钥是否变化、也能直接复用旧密文。
// 新代码请用 AesEncryptRandomIV。
//
// Deprecated: 保留它只是为了兼容已按旧文档（IV 与密钥相同）实现的第三方脚本。
func AesEncrypt(origData, key []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	blockSize := block.BlockSize()
	origData = PKCS5Padding(origData, blockSize)
	blockMode := cipher.NewCBCEncrypter(block, key[:blockSize])
	crypted := make([]byte, len(origData))
	blockMode.CryptBlocks(crypted, origData)
	return crypted, nil
}

// AesEncryptRandomIV 每次生成随机 IV 做 AES-CBC 加密，返回 IV 与密文。
// 调用方需要把 IV 一并交给解密方（接口里作为单独字段返回），
// 这样同一段明文每次的密文都不同。
func AesEncryptRandomIV(origData, key []byte) (iv, crypted []byte, err error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, err
	}
	blockSize := block.BlockSize()
	iv = make([]byte, blockSize)
	if _, err = cryptoRand.Read(iv); err != nil {
		return nil, nil, err
	}
	origData = PKCS5Padding(origData, blockSize)
	blockMode := cipher.NewCBCEncrypter(block, iv)
	crypted = make([]byte, len(origData))
	blockMode.CryptBlocks(crypted, origData)
	return iv, crypted, nil
}

// AesDecryptWithIV 用给定的 IV 解密 AesEncryptRandomIV 的产物
func AesDecryptWithIV(crypted, iv, key []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	if len(iv) != block.BlockSize() {
		return nil, errors.New("iv length must equal block size")
	}
	origData, err := cbcDecrypt(block, iv, crypted)
	if err != nil {
		return nil, err
	}
	return unpadding(origData)
}

// de
func AesDecrypt(crypted, key []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	origData, err := cbcDecrypt(block, key[:block.BlockSize()], crypted)
	if err != nil {
		return nil, err
	}
	return unpadding(origData)
}

// cbcDecrypt 做纯解密并挡住非法长度。
// cipher.CryptBlocks 遇到长度不是块大小整数倍的输入会直接 panic，
// 而密文可能来自外部输入，所以必须先校验。
func cbcDecrypt(block cipher.Block, iv, crypted []byte) ([]byte, error) {
	if len(crypted) == 0 || len(crypted)%block.BlockSize() != 0 {
		return nil, errors.New("ciphertext length must be a multiple of the block size")
	}
	origData := make([]byte, len(crypted))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(origData, crypted)
	return origData, nil
}

// Completion when the length is insufficient
func PKCS5Padding(ciphertext []byte, blockSize int) []byte {
	padding := blockSize - len(ciphertext)%blockSize
	padtext := bytes.Repeat([]byte{byte(padding)}, padding)
	return append(ciphertext, padtext...)
}

// Remove excess
func PKCS5UnPadding(origData []byte) (error, []byte) {
	length := len(origData)
	if length == 0 {
		return errors.New("empty plaintext"), nil
	}
	unpadding := int(origData[length-1])
	// 填充字节既不能是 0、也不能超过块大小或原文长度，
	// 否则 origData[:(length-unpadding)] 会越界 panic；而且必须逐字节校验，
	// 只在最后一位对上就接受的话，错误密钥解出来的垃圾有 1/256 概率被当成合法明文。
	if unpadding == 0 || unpadding > aes.BlockSize || unpadding > length {
		return errors.New("invalid padding"), nil
	}
	for _, b := range origData[length-unpadding:] {
		if int(b) != unpadding {
			return errors.New("invalid padding"), nil
		}
	}
	return nil, origData[:(length - unpadding)]
}

// unpadding 是 PKCS5UnPadding 的 error-后置版本，便于直接 return
func unpadding(origData []byte) ([]byte, error) {
	err, data := PKCS5UnPadding(origData)
	return data, err
}

// Generate 32-bit MD5 strings
func Md5(s string) string {
	h := md5.New()
	h.Write([]byte(s))
	return hex.EncodeToString(h.Sum(nil))
}

// Generating Random Verification Key
func GetRandomString(l int) string {
	str := "0123456789abcdefghijklmnopqrstuvwxyz"
	bytes := []byte(str)
	result := []byte{}
	r := rand.New(rand.NewSource(time.Now().UnixNano()))
	for i := 0; i < l; i++ {
		result = append(result, bytes[r.Intn(len(bytes))])
	}
	return string(result)
}
