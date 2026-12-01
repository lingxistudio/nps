package controllers

import (
	"encoding/hex"
	"net"
	"strings"
	"time"

	"ehang.io/nps/lib/common"
	"ehang.io/nps/lib/crypt"
	"github.com/astaxie/beego"
	"github.com/astaxie/beego/logs"
)

type AuthController struct {
	beego.Controller
}

// GetAuthKey 返回 auth_key 的密文。
// 这个接口本质上是把后台签名密钥交出去，所以三道闸门缺一不可：
// auth_key 没配置就无事可给；auth_crypt_key 还是默认值时密文等同于明文；
// 来源不在 auth_ip 里就不给（未配置时只允许本机）。
func (s *AuthController) GetAuthKey() {
	m := make(map[string]interface{})
	defer func() {
		s.Data["json"] = m
		s.ServeJSON()
	}()
	authKey := strings.TrimSpace(beego.AppConfig.String("auth_key"))
	cryptKey := beego.AppConfig.String("auth_crypt_key")
	if authKey == "" {
		m["status"] = 0
		m["msg"] = "auth_key is empty, configure it first"
		return
	}
	// 默认值 + 固定 IV 就等于公开 auth_key，直接拒绝
	if len(cryptKey) != 16 || common.IsWeakSecret(cryptKey) {
		m["status"] = 0
		m["msg"] = "auth_crypt_key must be 16 bytes and must not be a default value"
		return
	}
	if !authKeyAllowedIP(s.Ctx.Input.IP()) {
		logs.Warn("[auth] getauthkey refused, source %s is not in auth_ip", s.Ctx.Input.IP())
		m["status"] = 0
		m["msg"] = "source ip is not allowed, set auth_ip in nps.conf"
		return
	}
	iv, b, err := crypt.AesEncryptRandomIV([]byte(authKey), []byte(cryptKey))
	if err != nil {
		m["status"] = 0
		return
	}
	m["status"] = 1
	m["crypt_auth_key"] = hex.EncodeToString(b)
	m["iv"] = hex.EncodeToString(iv)
	m["crypt_type"] = "aes cbc"
}

// authKeyAllowedIP 限制谁能取回 auth_key。auth_ip 留空时只允许本机回环，
// 因为这接口返回的是后台签名密钥的密文，等同后台入口，默认不该对公网开放。
func authKeyAllowedIP(rawIP string) bool {
	ip := net.ParseIP(strings.Trim(strings.TrimSpace(rawIP), "[]"))
	if ip == nil {
		return false
	}
	list := common.NewIPList(beego.AppConfig.String("auth_ip"))
	if list.Empty() {
		return ip.IsLoopback()
	}
	return list.Contains(ip)
}

func (s *AuthController) GetTime() {
	m := make(map[string]interface{})
	m["time"] = time.Now().Unix()
	s.Data["json"] = m
	s.ServeJSON()
}
