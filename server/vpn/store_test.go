package vpn

import (
	"path/filepath"
	"testing"
	"time"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	return NewStore(filepath.Join(t.TempDir(), accountsFileName))
}

func TestStoreAccountLifecycle(t *testing.T) {
	store := newTestStore(t)
	acc, err := store.Add("alice", "Passw0rd!", "", "笔记本")
	if err != nil {
		t.Fatalf("add account: %v", err)
	}
	if acc.Id != 1 {
		t.Fatalf("first account id = %d, want 1", acc.Id)
	}
	if _, err := store.Add("alice", "Passw0rd!", "", ""); err == nil {
		t.Fatal("duplicate name in the same protocol scope must fail")
	}
	// 同名的不同协议是允许的：一个账号只给 SSTP 用很常见
	if _, err := store.Add("alice", "Passw0rd!", "sstp", ""); err != nil {
		t.Fatalf("same name under another protocol should be allowed: %v", err)
	}
	if _, err := store.Add("bob", "short", "", ""); err == nil {
		t.Fatal("password shorter than the minimum must fail")
	}
	if _, err := store.Add("bad name", "Passw0rd!", "", ""); err == nil {
		t.Fatal("name with a space must fail")
	}
	if _, err := store.Add("carol", "Passw0rd!", "wireguard", ""); err == nil {
		t.Fatal("unknown protocol must fail")
	}

	bob, err := store.Add("bob", "Passw0rd!", "pptp", "")
	if err != nil {
		t.Fatalf("add bob: %v", err)
	}
	if got := len(store.Users("")); got != 3 {
		t.Fatalf("Users(\"\") = %d, want 3", got)
	}
	if got := len(store.Users("sstp")); got != 2 {
		t.Fatalf("Users(sstp) = %d, want 2 (generic + sstp)", got)
	}
	if err := store.SetDisabled(bob.Id, true); err != nil {
		t.Fatalf("disable bob: %v", err)
	}
	// bob 停用后只剩通用账号 alice 还能用于 pptp
	pptpUsers := store.Users("pptp")
	if len(pptpUsers) != 1 || pptpUsers[0].Name != "alice" {
		t.Fatalf("Users(pptp) = %+v after disabling bob, want only alice", pptpUsers)
	}
	if err := store.SetPassword(bob.Id, "NextPass1"); err != nil {
		t.Fatalf("set password: %v", err)
	}
	store.AddFlow("bob", 1024, 2048)

	// 重新加载：改动必须已经落盘
	reloaded := NewStore(store.path)
	list := reloaded.List()
	if len(list) != 3 {
		t.Fatalf("reloaded accounts = %d, want 3", len(list))
	}
	for _, a := range list {
		if a.Name == "bob" {
			if !a.Disabled || a.Password != "NextPass1" || a.RxBytes != 1024 || a.TxBytes != 2048 {
				t.Fatalf("reloaded bob = %+v", a)
			}
		}
	}
	if err := reloaded.Delete(bob.Id); err != nil {
		t.Fatalf("delete bob: %v", err)
	}
	if err := reloaded.Delete(bob.Id); err == nil {
		t.Fatal("deleting a missing account must fail")
	}
	if got := len(NewStore(store.path).List()); got != 2 {
		t.Fatalf("accounts after delete = %d, want 2", got)
	}
}

func TestStoreStatsAndFlow(t *testing.T) {
	store := newTestStore(t)
	if _, err := store.Add("alice", "Passw0rd!", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Add("bob", "Passw0rd!", "", ""); err != nil {
		t.Fatal(err)
	}
	store.AddFlow("alice", 100, 200)
	store.AddFlow("alice", 50, 50)
	store.AddFlow("nobody", 999, 999) // 账号已删除时静默忽略
	total, enabled, rx, tx := store.Stats()
	if total != 2 || enabled != 2 || rx != 150 || tx != 250 {
		t.Fatalf("stats = %d/%d/%d/%d, want 2/2/150/250", total, enabled, rx, tx)
	}
}

func TestSessionReportListAndFold(t *testing.T) {
	store := newTestStore(t)
	if _, err := store.Add("alice", "Passw0rd!", "", ""); err != nil {
		t.Fatal(err)
	}
	ss := NewSessionStore(time.Minute, store)

	ss.Report([]SessionReport{{Protocol: "sstp", User: "alice", ClientIP: "1.2.3.4", VpnIP: "192.168.100.2", RxBytes: 1000, TxBytes: 4000}})
	if online, _, _ := ss.Totals(); online != 1 {
		t.Fatalf("online = %d, want 1", online)
	}
	// 同一 user+client_ip 的第二次上报更新同一会话，而不是新增一条
	ss.Report([]SessionReport{{Protocol: "sstp", User: "alice", ClientIP: "1.2.3.4", VpnIP: "192.168.100.2", RxBytes: 2000, TxBytes: 8000}})
	list := ss.List()
	if len(list) != 1 {
		t.Fatalf("sessions = %d, want 1", len(list))
	}
	if list[0].RxBytes != 2000 || list[0].TxBytes != 8000 {
		t.Fatalf("session flow = %d/%d, want 2000/8000", list[0].RxBytes, list[0].TxBytes)
	}
	if list[0].VpnIP != "192.168.100.2" || list[0].ClientIP != "1.2.3.4" {
		t.Fatalf("session addresses = %q/%q", list[0].ClientIP, list[0].VpnIP)
	}

	// 上报流量回退（脚本读到未更新的计数）不能把累计值算小
	ss.Report([]SessionReport{{Protocol: "sstp", User: "alice", ClientIP: "1.2.3.4", RxBytes: 10, TxBytes: 10}})
	if got := ss.List()[0]; got.RxBytes != 2000 || got.TxBytes != 8000 {
		t.Fatalf("flow went backwards: %d/%d", got.RxBytes, got.TxBytes)
	}

	// closed 上报：会话消失，流量并进账号总计
	ss.Report([]SessionReport{{Protocol: "sstp", User: "alice", ClientIP: "1.2.3.4", RxBytes: 2000, TxBytes: 8000, Closed: true}})
	if online, _, _ := ss.Totals(); online != 0 {
		t.Fatalf("online after close = %d, want 0", online)
	}
	_, _, rx, tx := store.Stats()
	if rx != 2000 || tx != 8000 {
		t.Fatalf("account flow after close = %d/%d, want 2000/8000", rx, tx)
	}
	// 重复 closed 不能重复累加
	ss.Report([]SessionReport{{Protocol: "sstp", User: "alice", ClientIP: "1.2.3.4", RxBytes: 2000, TxBytes: 8000, Closed: true}})
	if _, _, rx, tx := store.Stats(); rx != 2000 || tx != 8000 {
		t.Fatalf("flow counted twice: %d/%d", rx, tx)
	}
}

func TestSessionRateAndPrune(t *testing.T) {
	store := newTestStore(t)
	if _, err := store.Add("alice", "Passw0rd!", "", ""); err != nil {
		t.Fatal(err)
	}
	ss := NewSessionStore(time.Second, store)
	ss.Report([]SessionReport{{Protocol: "pptp", User: "alice", ClientIP: "5.6.7.8", RxBytes: 0, TxBytes: 0}})
	// 手写时间戳模拟「上一次上报在 2 秒前」，避免测试真的 sleep 两秒
	for _, v := range ss.sessions {
		v.sampleAt -= 2
		v.LastSeen = time.Now().Unix()
	}
	ss.Report([]SessionReport{{Protocol: "pptp", User: "alice", ClientIP: "5.6.7.8", RxBytes: 2000, TxBytes: 6000}})
	got := ss.List()[0]
	if got.RxRate != 1000 || got.TxRate != 3000 {
		t.Fatalf("rate = %d/%d, want 1000/3000", got.RxRate, got.TxRate)
	}

	// 超过 idle 不再上报：会话被清理，流量并进账号总计
	time.Sleep(1200 * time.Millisecond)
	if online, _, _ := ss.Totals(); online != 0 {
		t.Fatalf("expired session still online: %d", online)
	}
	if _, _, rx, tx := store.Stats(); rx != 2000 || tx != 6000 {
		t.Fatalf("expired session flow = %d/%d, want 2000/6000", rx, tx)
	}
}
