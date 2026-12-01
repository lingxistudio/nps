package proxy

import (
	"io"
	"net"
	"testing"
	"time"

	"ehang.io/nps/lib/conn"
	"ehang.io/nps/lib/file"
)

// ssTestBridge 用一条本地管道冒充内网隧道，让测试不依赖 npc
type ssTestBridge struct {
	host   chan string
	target net.Conn
}

func (b *ssTestBridge) SendLinkInfo(clientId int, link *conn.Link, t *file.Tunnel) (net.Conn, error) {
	b.host <- link.Host
	return b.target, nil
}

// 端到端握手：客户端按 shadowsocks AEAD 发送 salt + 地址 + 数据，
// 服务端要解析出目标地址并把明文双向转发
func TestShadowsocksHandleConn(t *testing.T) {
	clientSide, serverSide := net.Pipe()
	remoteSide, tunnelSide := net.Pipe()
	defer remoteSide.Close()
	defer clientSide.Close()

	bridge := &ssTestBridge{host: make(chan string, 1), target: tunnelSide}
	task := &file.Tunnel{
		Id:       1,
		Port:     8388,
		Mode:     "shadowsocks",
		AuthUser: "aes-128-gcm",
		AuthPass: "pass",
		Client:   &file.Client{Id: 2, Cnf: &file.Config{}},
		Flow:     &file.Flow{},
		Target:   &file.Target{},
	}
	go NewShadowsocksModeServer(bridge, task).handleConn(serverSide)

	conf, err := parseSsCipher(task.AuthUser, task.AuthPass)
	if err != nil {
		t.Fatal(err)
	}
	salt := make([]byte, conf.saltLen)
	aead, err := newSsAEAD(conf.key, salt)
	if err != nil {
		t.Fatal(err)
	}
	writer := newSsChunkWriter(clientSide, aead, salt)
	req := append([]byte{ipV4, 10, 0, 0, 8, 0, 80}, []byte("hello")...)
	go writer.Write(req)

	select {
	case host := <-bridge.host:
		if host != "10.0.0.8:80" {
			t.Fatalf("target address: got %s, want 10.0.0.8:80", host)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("bridge was not called, handshake failed")
	}

	got := make([]byte, 5)
	if _, err := io.ReadFull(remoteSide, got); err != nil {
		t.Fatalf("read forwarded data: %s", err)
	}
	if string(got) != "hello" {
		t.Fatalf("forwarded data: got %q, want %q", got, "hello")
	}

	// 回程：内网目标的数据要按服务端自己的 salt 加密后发回客户端
	go remoteSide.Write([]byte("world"))
	serverSalt := make([]byte, conf.saltLen)
	if _, err := io.ReadFull(clientSide, serverSalt); err != nil {
		t.Fatalf("read server salt: %s", err)
	}
	readAead, err := newSsAEAD(conf.key, serverSalt)
	if err != nil {
		t.Fatal(err)
	}
	resp := make([]byte, 5)
	if _, err := io.ReadFull(newSsChunkReader(clientSide, readAead), resp); err != nil {
		t.Fatalf("read response: %s", err)
	}
	if string(resp) != "world" {
		t.Fatalf("response data: got %q, want %q", resp, "world")
	}
}
