package vpn

// 判定层的回归用例。
//
// 这一层的判据被四个地方共用（后台开关、部署计划、启动恢复、后端探测），
// 分叉一次就会复现 0.36.0→0.36.5 那类故障：Save 拒绝的组合，Restore 却照跑，
// 于是每次启动都去抢 UDP 500 报错，页面还显示「已启用」。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/astaxie/beego"
)

// portsForTest 把协议声明的端口换成空闲端口，免得测试去抢 443 / 1723。
// 判定层只看协议名与端口号，不看具体是哪个号，换掉不影响被测逻辑。
func portsForTest(t *testing.T, p Protocol, mode string) []RelayPort {
	t.Helper()
	base := DirectPorts(p)
	if mode == ModeRelay {
		base = RelayPorts(p)
	}
	out := make([]RelayPort, 0, len(base))
	for _, rp := range base {
		if rp.Proto != "tcp" && rp.Proto != "udp" {
			continue
		}
		out = append(out, RelayPort{Proto: rp.Proto, Port: freePort(t, rp.Proto), Target: "127.0.0.1:9"})
	}
	return out
}

// writeServices 把一份入口表写成 vpn_services.json
func writeServices(t *testing.T, path string, list []RelayService) {
	t.Helper()
	data, err := json.Marshal(list)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatalf("write: %v", err)
	}
}

// Save 接受的组合，Restore 必须原样保留；Save 拒绝的组合，Restore 必须把配置改成停用。
//
// 两边共用 evaluate() 之后，这条不变式由类型系统保证，这里再锁一次：
// 以后谁把判据改回某个函数内部，测试会当场红。
func TestEvaluateAgreesBetweenSaveAndRestore(t *testing.T) {
	defer Relay().StopAll()
	for _, p := range Protocols() {
		for _, mode := range []string{ModeRelay, ModeDirect} {
			ports := portsForTest(t, p, mode)
			o := evaluate(RelayService{Protocol: p.Name, Enabled: true, Mode: mode, Ports: ports})

			// Save 这一侧：接受当且仅当判定说「可以起监听」
			saveStore := NewServiceStore(filepath.Join(t.TempDir(), servicesFileName))
			saveErr := saveStore.Save(p.Name, ports, true, mode)
			if (saveErr == nil) != o.Startable() {
				t.Errorf("%s/%s: Save err=%v but evaluate says Startable=%v (block=%q conflict=%q)",
					p.Name, mode, saveErr, o.Startable(), o.Block, o.Conflict)
			}

			// Restore 这一侧：判定说不该启用时必须被关掉
			path := filepath.Join(t.TempDir(), servicesFileName)
			writeServices(t, path, []RelayService{
				{Protocol: p.Name, Enabled: true, Mode: mode, Ports: ports, UpdatedAt: 1},
			})
			restoreStore := NewServiceStore(path)
			restoreStore.Restore()
			got, ok := restoreStore.Get(p.Name)
			if !ok || got.Enabled != o.Runnable() {
				t.Errorf("%s/%s: after Restore enabled=%v ok=%v, want %v (block=%q)",
					p.Name, mode, got.Enabled, ok, o.Runnable(), o.Block)
			}
			Relay().Stop(p.Name)
		}
	}
}

// 判定顺序：协议与拓扑的问题必须先于端口问题。
//
// TestServiceStoreRejectsEdgeOnly 传的是空端口列表，期望拿到「不能中继」的原因；
// 顺序反了就会拿到没有信息量的「no port to listen on」，页面上也就说不出
// 为什么 PPTP 不能开中继。
func TestEvaluateReportsBlockBeforePorts(t *testing.T) {
	o := evaluate(RelayService{Protocol: "pptp", Mode: ModeRelay})
	if o.Block == "" {
		t.Fatal("pptp must not be relayable")
	}
	if o.Block == "no port to listen on" {
		t.Errorf("port problem must not mask the relay problem: %q", o.Block)
	}
	if !strings.Contains(o.Block, "GRE") {
		t.Errorf("block reason should name the real cause (GRE): %q", o.Block)
	}
	// 端口没问题时才轮到端口检查
	if o := evaluate(RelayService{Protocol: "sstp", Mode: ModeRelay}); o.Block != "no port to listen on" {
		t.Errorf("sstp with no ports should fail on ports, got %q", o.Block)
	}
}

// 直连模式必须清掉 target：留着旧的转发地址，页面会显示一个根本不存在的转发关系
func TestEvaluateClearsTargetInDirect(t *testing.T) {
	o := evaluate(RelayService{
		Protocol: "pptp", Enabled: true, Mode: ModeDirect,
		Ports: []RelayPort{{Proto: "tcp", Port: 1723, Target: "127.0.0.1:10443"}},
	})
	if len(o.Ports) != 1 || o.Ports[0].Target != "" {
		t.Fatalf("direct mode must drop target, got %+v", o.Ports)
	}
	// 中继模式原样保留
	o = evaluate(RelayService{
		Protocol: "sstp", Enabled: true, Mode: ModeRelay,
		Ports: []RelayPort{{Proto: "tcp", Port: 443, Target: "127.0.0.1:10443"}},
	})
	if len(o.Ports) != 1 || o.Ports[0].Target != "127.0.0.1:10443" {
		t.Fatalf("relay mode must keep target, got %+v", o.Ports)
	}
}

// 升级删掉的协议要能被认出来，Restore 据此把配置清掉。
// 认不出来的话页面会渲染出一行没有名字的协议，点启用还只会报「不支持」。
func TestEvaluateFlagsRemovedProtocol(t *testing.T) {
	o := evaluate(RelayService{Protocol: "shadowsocks", Enabled: true, Mode: ModeDirect,
		Ports: []RelayPort{{Proto: "tcp", Port: 8388}}})
	if o.Known {
		t.Fatal("a protocol removed from the table must be reported as unknown")
	}
	if o.Runnable() {
		t.Fatal("unknown protocol must not be runnable")
	}
	if !strings.Contains(o.Block, "shadowsocks") {
		t.Errorf("block reason should name the protocol: %q", o.Block)
	}
}

// 未知协议连停用都要拒绝：写进一条 Restore 下次又要删掉的配置没有意义
func TestSaveRejectsRemovedProtocol(t *testing.T) {
	s := NewServiceStore(filepath.Join(t.TempDir(), servicesFileName))
	err := s.Save("shadowsocks", []RelayPort{{Proto: "tcp", Port: 8388}}, false, ModeDirect)
	if err == nil || !strings.Contains(err.Error(), "shadowsocks") {
		t.Fatalf("want unsupported-protocol error, got %v", err)
	}
	if _, ok := s.Get("shadowsocks"); ok {
		t.Fatal("rejected entry must not be saved")
	}
}

// Restore 连已停用的未知协议也要删掉，否则它会一直留在表里
func TestRestoreDropsRemovedProtocol(t *testing.T) {
	path := filepath.Join(t.TempDir(), servicesFileName)
	writeServices(t, path, []RelayService{
		{Protocol: "shadowsocks", Enabled: false, Mode: ModeDirect, UpdatedAt: 1,
			Ports: []RelayPort{{Proto: "tcp", Port: 8388}}},
	})
	s := NewServiceStore(path)
	s.Restore()
	if _, ok := s.Get("shadowsocks"); ok {
		t.Fatal("removed protocol must be dropped from the store")
	}
	if reloaded, ok := NewServiceStore(path).Get("shadowsocks"); ok {
		t.Fatalf("drop must be persisted, got %+v", reloaded)
	}
}

// 与 nps 自己的端口撞上时，提示必须给出两条都能照做的路
func TestOwnPortConflictGivesTwoWayOut(t *testing.T) {
	old := beego.AppConfig.String("https_proxy_port")
	if err := beego.AppConfig.Set("https_proxy_port", "443"); err != nil {
		t.Fatalf("set config: %v", err)
	}
	defer func() { _ = beego.AppConfig.Set("https_proxy_port", old) }()

	msg := ownPortConflict("sstp", []RelayPort{{Proto: "tcp", Port: 443}})
	if msg == "" {
		t.Fatal("port 443 must conflict with https_proxy_port")
	}
	for _, want := range []string{"443", "https_proxy_port", "留空", "固定连 443"} {
		if !strings.Contains(msg, want) {
			t.Errorf("conflict message should mention %q: %s", want, msg)
		}
	}
	// 没撞就别说话
	if got := ownPortConflict("sstp", []RelayPort{{Proto: "tcp", Port: freePort(t, "tcp")}}); got != "" {
		t.Errorf("free port must not conflict, got %q", got)
	}
}
