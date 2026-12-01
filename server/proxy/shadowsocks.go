package proxy

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"

	"ehang.io/nps/lib/common"
	"ehang.io/nps/lib/conn"
	"ehang.io/nps/lib/file"
	"github.com/astaxie/beego/logs"
)

// shadowsocks AEAD（2017 版 TCP 流）只需要标准库的 AES-GCM，
// 这里只实现 aes-128-gcm 与 aes-256-gcm；chacha20-ietf-poly1305
// 需要 x/crypto，为了不新增依赖先不提供。
const ssMaxChunk = 0x3FFF

// ssCipher 是解析后的握手参数
type ssCipher struct {
	key     []byte
	saltLen int
}

var ssKeyLens = map[string]int{
	"aes-128-gcm": 16,
	"aes-256-gcm": 32,
}

// parseSsCipher 解析加密方式与密码。加密方式存在隧道字段 AuthUser，
// 密码存在 AuthPass，两者都为空时给出默认值，只在启动阶段报错。
func parseSsCipher(method, password string) (*ssCipher, error) {
	method = strings.ToLower(strings.TrimSpace(method))
	if method == "" {
		method = "aes-256-gcm"
	}
	keyLen, ok := ssKeyLens[method]
	if !ok {
		return nil, errors.New("unsupported shadowsocks method " + method + ", only aes-128-gcm and aes-256-gcm are supported")
	}
	if password == "" {
		return nil, errors.New("shadowsocks password is empty, set the tunnel password")
	}
	//AEAD 2017 的 salt 长度与密钥长度相同
	return &ssCipher{key: ssEVPBytesToKey(password, keyLen), saltLen: keyLen}, nil
}

// ssEVPBytesToKey 是 shadowsocks 从密码派生主密钥的方式（OpenSSL EVP_BytesToKey，MD5 无 salt 迭代）
func ssEVPBytesToKey(password string, keyLen int) []byte {
	var out, prev []byte
	for len(out) < keyLen {
		h := md5.New()
		h.Write(prev)
		h.Write([]byte(password))
		prev = h.Sum(nil)
		out = append(out, prev...)
	}
	return out[:keyLen]
}

// ssSubkey 按 HKDF-SHA1 从主密钥与 salt 派生子密钥
func ssSubkey(key, salt []byte, length int) []byte {
	extract := hmac.New(sha1.New, salt)
	extract.Write(key)
	prk := extract.Sum(nil)

	subkey := make([]byte, 0, length)
	var block []byte
	for i := byte(1); len(subkey) < length; i++ {
		expand := hmac.New(sha1.New, prk)
		expand.Write(block)
		expand.Write([]byte("ss-subkey"))
		expand.Write([]byte{i})
		block = expand.Sum(nil)
		subkey = append(subkey, block...)
	}
	return subkey[:length]
}

// ssIncreaseNonce 按小端序给 nonce 加一
func ssIncreaseNonce(nonce []byte) {
	for i := range nonce {
		nonce[i]++
		if nonce[i] != 0 {
			return
		}
	}
}

// ssChunkReader 解出逐个 chunk 的明文
type ssChunkReader struct {
	r       io.Reader
	aead    cipher.AEAD
	nonce   []byte
	payload []byte
}

func newSsChunkReader(r io.Reader, aead cipher.AEAD) *ssChunkReader {
	return &ssChunkReader{r: r, aead: aead, nonce: make([]byte, aead.NonceSize())}
}

func (r *ssChunkReader) Read(p []byte) (int, error) {
	if len(r.payload) == 0 {
		head := make([]byte, 2+r.aead.Overhead())
		if _, err := io.ReadFull(r.r, head); err != nil {
			return 0, err
		}
		if _, err := r.aead.Open(head[:0], r.nonce, head, nil); err != nil {
			return 0, errors.New("shadowsocks length chunk decrypt failed: wrong password or method")
		}
		ssIncreaseNonce(r.nonce)
		size := int(binary.BigEndian.Uint16(head[:2]))
		if size <= 0 || size > ssMaxChunk {
			return 0, errors.New("shadowsocks invalid chunk length")
		}
		body := make([]byte, size+r.aead.Overhead())
		if _, err := io.ReadFull(r.r, body); err != nil {
			return 0, err
		}
		if _, err := r.aead.Open(body[:0], r.nonce, body, nil); err != nil {
			return 0, errors.New("shadowsocks payload decrypt failed")
		}
		ssIncreaseNonce(r.nonce)
		r.payload = body[:size]
	}
	n := copy(p, r.payload)
	r.payload = r.payload[n:]
	return n, nil
}

// ssChunkWriter 把明文切成 chunk 加密后写出，首次写之前先发自己的 salt
type ssChunkWriter struct {
	w       io.Writer
	aead    cipher.AEAD
	nonce   []byte
	salt    []byte
	saltOut bool
}

func newSsChunkWriter(w io.Writer, aead cipher.AEAD, salt []byte) *ssChunkWriter {
	return &ssChunkWriter{w: w, aead: aead, nonce: make([]byte, aead.NonceSize()), salt: salt}
}

func (w *ssChunkWriter) Write(p []byte) (int, error) {
	var out []byte
	if !w.saltOut {
		out = append(out, w.salt...)
		w.saltOut = true
	}
	written := 0
	for len(p) > 0 {
		n := len(p)
		if n > ssMaxChunk {
			n = ssMaxChunk
		}
		size := make([]byte, 2)
		binary.BigEndian.PutUint16(size, uint16(n))
		out = w.aead.Seal(out, w.nonce, size, nil)
		ssIncreaseNonce(w.nonce)
		out = w.aead.Seal(out, w.nonce, p[:n], nil)
		ssIncreaseNonce(w.nonce)
		p = p[n:]
		written += n
	}
	if _, err := w.w.Write(out); err != nil {
		return 0, err
	}
	return written, nil
}

// ssConn 让上层把 shadowsocks 通道当成普通 net.Conn 使用
type ssConn struct {
	net.Conn
	r io.Reader
	w io.Writer
}

func (c *ssConn) Read(p []byte) (int, error)  { return c.r.Read(p) }
func (c *ssConn) Write(p []byte) (int, error) { return c.w.Write(p) }

// ssReadAddress 读取首个 chunk 里的目标地址（SOCKS5 地址格式）
func ssReadAddress(r io.Reader) (string, error) {
	atyp := make([]byte, 1)
	if _, err := io.ReadFull(r, atyp); err != nil {
		return "", err
	}
	var host string
	switch atyp[0] {
	case ipV4:
		ip := make(net.IP, net.IPv4len)
		if _, err := io.ReadFull(r, ip); err != nil {
			return "", err
		}
		host = ip.String()
	case ipV6:
		ip := make(net.IP, net.IPv6len)
		if _, err := io.ReadFull(r, ip); err != nil {
			return "", err
		}
		host = ip.String()
	case domainName:
		length := make([]byte, 1)
		if _, err := io.ReadFull(r, length); err != nil {
			return "", err
		}
		domain := make([]byte, int(length[0]))
		if _, err := io.ReadFull(r, domain); err != nil {
			return "", err
		}
		host = string(domain)
	default:
		return "", errors.New("shadowsocks unsupported address type")
	}
	portBytes := make([]byte, 2)
	if _, err := io.ReadFull(r, portBytes); err != nil {
		return "", err
	}
	return net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(portBytes)))), nil
}

type ShadowsocksModeServer struct {
	BaseServer
	listener net.Listener
	guard    *common.AccessGuard
}

// cipherConf 取该隧道的加密方式与密码
func (s *ShadowsocksModeServer) cipherConf() (string, string) {
	return s.task.AuthUser, s.task.AuthPass
}

func (s *ShadowsocksModeServer) handleConn(c net.Conn) {
	method, password := s.cipherConf()
	conf, err := parseSsCipher(method, password)
	if err != nil {
		logs.Warn("shadowsocks tunnel %d: %s", s.task.Id, err.Error())
		c.Close()
		return
	}
	salt := make([]byte, conf.saltLen)
	if _, err := io.ReadFull(c, salt); err != nil {
		logs.Trace("shadowsocks read client salt error %s", err.Error())
		c.Close()
		return
	}
	clientAead, err := newSsAEAD(conf.key, salt)
	if err != nil {
		c.Close()
		return
	}
	reader := newSsChunkReader(c, clientAead)
	addr, err := ssReadAddress(reader)
	if err != nil {
		logs.Warn("shadowsocks read target address error %s", err.Error())
		c.Close()
		return
	}

	//回程要带自己的 salt 与独立子密钥
	serverSalt := make([]byte, conf.saltLen)
	if _, err := rand.Read(serverSalt); err != nil {
		c.Close()
		return
	}
	serverAead, err := newSsAEAD(conf.key, serverSalt)
	if err != nil {
		c.Close()
		return
	}
	writer := newSsChunkWriter(c, serverAead, serverSalt)
	s.DealClient(conn.NewConn(&ssConn{Conn: c, r: reader, w: writer}), s.task.Client, addr, nil, common.CONN_TCP, nil, s.task.Flow, s.task.Target.LocalProxy)
}

func newSsAEAD(key, salt []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(ssSubkey(key, salt, len(key)))
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func (s *ShadowsocksModeServer) Start() error {
	method, password := s.cipherConf()
	if _, err := parseSsCipher(method, password); err != nil {
		logs.Error("shadowsocks tunnel id %d can not start: %s", s.task.Id, err.Error())
		return err
	}
	methodName := strings.ToLower(strings.TrimSpace(method))
	if methodName == "" {
		methodName = "aes-256-gcm"
	}
	s.guard = TaskGuard(s.task)
	if s.guard != nil && !s.guard.Disabled() {
		logs.Info(guardDescription(s.guard, s.task.Port))
	}
	logs.Info("shadowsocks tunnel %d listening on port %d, method %s", s.task.Id, s.task.Port, methodName)
	return conn.NewTcpListenerAndProcess(s.task.ServerIp+":"+strconv.Itoa(s.task.Port), func(c net.Conn) {
		c = common.TuneConn(c)
		if s.guard != nil {
			if ok, reason := s.guard.Check(c.RemoteAddr()); !ok {
				logReject(c.RemoteAddr(), reason)
				rejectConn(c)
				return
			}
		}
		if err := s.CheckFlowAndConnNum(s.task.Client); err != nil {
			logs.Warn("client id %d, task id %d, error %s, when shadowsocks connection", s.task.Client.Id, s.task.Id, err.Error())
			c.Close()
			return
		}
		logs.Trace("New shadowsocks connection,client %d,remote address %s", s.task.Client.Id, c.RemoteAddr())
		s.handleConn(c)
		s.task.Client.AddConn()
	}, &s.listener)
}

func NewShadowsocksModeServer(bridge NetBridge, task *file.Tunnel) *ShadowsocksModeServer {
	s := new(ShadowsocksModeServer)
	s.bridge = bridge
	s.task = task
	return s
}

func (s *ShadowsocksModeServer) Close() error {
	return s.listener.Close()
}
