package vpn

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// accel-pppd 的 [cli] 段是采集的唯一入口。地址与密码都从实际生效的配置文件里读，
// 这样一键部署、手工改配置、换端口三种情况下不会和 nps 里存的那份对不上。
func TestParseAccelCLIReadsSection(t *testing.T) {
	conf := "[ppp]\nmtu=1400\n\n[cli]\ntcp=127.0.0.1:2001\npassword=nps-local-cli\n\n[log]\nlevel=3\n"
	cli, ok := parseAccelCLI(conf)
	if !ok {
		t.Fatal("应当解析出 [cli] 段")
	}
	if cli.Host != "127.0.0.1" || cli.Port != "2001" || cli.Password != "nps-local-cli" {
		t.Fatalf("解析结果不对: %+v", cli)
	}
}

// 没有 [cli] 段时必须报「不可用」，而不是拿空密码去连 2001
func TestParseAccelCLIMissingSection(t *testing.T) {
	if _, ok := parseAccelCLI("[ppp]\nmtu=1400\n"); ok {
		t.Fatal("没有 [cli] 段时不该返回可用")
	}
	// 有段但没密码同样不可用
	if _, ok := parseAccelCLI("[cli]\ntcp=127.0.0.1:2001\n"); ok {
		t.Fatal("缺 password 时不该返回可用")
	}
}

// 监听在 0.0.0.0 时本地采集要走回环
func TestParseAccelCLIWildcardBind(t *testing.T) {
	cli, ok := parseAccelCLI("[cli]\ntcp=0.0.0.0:2001\npassword=x\n")
	if !ok {
		t.Fatal("应当解析出 [cli] 段")
	}
	if cli.Host != "127.0.0.1" {
		t.Fatalf("通配地址应改走回环，实际 %q", cli.Host)
	}
}

// show sessions 的表格：表头与分隔线形状随版本有差异，所以按「首列是 ppp 接口」认数据行。
func TestParseAccelSessions(t *testing.T) {
	out := " ifname | username |  calling-sid  |      ip       | type | comp | state  |  uptime  \n" +
		"--------+----------+---------------+---------------+------+------+--------+----------\n" +
		" ppp0   | admin    | 59.58.246.13  | 192.168.100.2 | pptp | mppe | active | 00:00:23 \n" +
		" ppp1   | bob      | 1.2.3.4       | 192.168.100.3 | sstp | none | active | 00:01:02 \n"
	list := parseAccelSessions(out)
	if len(list) != 2 {
		t.Fatalf("应当解析出 2 条会话，实际 %d: %+v", len(list), list)
	}
	if list[0].Ifname != "ppp0" || list[0].User != "admin" || list[0].Type != "pptp" ||
		list[0].CallingID != "59.58.246.13" || list[0].IP != "192.168.100.2" || list[0].State != "active" {
		t.Fatalf("第一条会话字段不对: %+v", list[0])
	}
	if list[1].Type != "sstp" {
		t.Fatalf("协议名要取 type 列，实际 %q", list[1].Type)
	}
}

// 表头本身不该被当成会话
func TestParseAccelSessionsHeaderOnly(t *testing.T) {
	out := " ifname | username | calling-sid | ip | type | comp | state | uptime \n" +
		"--------+----------+-------------+----+------+------+-------+--------\n"
	if got := parseAccelSessions(out); len(got) != 0 {
		t.Fatalf("空表应当解析出 0 条，实际 %d", len(got))
	}
}

// Poll 一轮：会话进在线表、流量取 sysfs；下一轮会话消失时补 closed 并结算。
func TestCollectorPollTracksSessions(t *testing.T) {
	sysfs := t.TempDir()
	stats := filepath.Join(sysfs, "ppp0", "statistics")
	if err := os.MkdirAll(stats, 0755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(stats, "rx_bytes"), "1000\n")
	writeTestFile(t, filepath.Join(stats, "tx_bytes"), "2000\n")

	sessions := NewSessionStore(time.Minute, nil)
	c := newCollector("/nonexistent.conf", time.Second, sysfs, sessions)
	c.cli, c.haveCLI = accelCLI{Host: "127.0.0.1", Port: "2001", Password: "x"}, true
	c.run = func(accelCLI) (string, error) {
		return " ifname | username | calling-sid | ip | type | comp | state | uptime \n" +
			"--------+----------+-------------+----+------+------+-------+--------\n" +
			" ppp0   | admin    | 59.58.246.13| 192.168.100.2 | pptp | mppe | active | 00:00:23 \n", nil
	}
	c.Poll()

	online, rx, tx := sessions.Totals()
	if online != 1 {
		t.Fatalf("应当有 1 个在线会话，实际 %d", online)
	}
	if rx != 1000 || tx != 2000 {
		t.Fatalf("流量应取自 sysfs（1000/2000），实际 %d/%d", rx, tx)
	}
	list := sessions.List()
	if list[0].Protocol != "pptp" || list[0].User != "admin" || list[0].VpnIP != "192.168.100.2" || list[0].ClientIP != "59.58.246.13" {
		t.Fatalf("会话字段不对: %+v", list[0])
	}

	// 会话消失：应结算并从在线表移除
	c.run = func(accelCLI) (string, error) {
		return " ifname | username | calling-sid | ip | type | comp | state | uptime \n", nil
	}
	c.Poll()
	if online, _, _ := sessions.Totals(); online != 0 {
		t.Fatalf("会话消失后在线数应为 0，实际 %d", online)
	}
}

// accel-cmd 不在或连不上时，采集只记原因，不能 panic，也不能把已有会话清空。
func TestCollectorPollSurvivesCommandError(t *testing.T) {
	sessions := NewSessionStore(time.Minute, nil)
	c := newCollector("/nonexistent.conf", time.Second, t.TempDir(), sessions)
	c.cli, c.haveCLI = accelCLI{Host: "127.0.0.1", Port: "2001", Password: "x"}, true
	c.run = func(accelCLI) (string, error) { return "", errors.New("connection refused") }
	c.Poll()

	if ok, msg, _ := collectorStatusOf(c); ok || msg == "" {
		t.Fatalf("应当记录错误原因，实际 ok=%v msg=%q", ok, msg)
	}
	if online, _, _ := sessions.Totals(); online != 0 {
		t.Fatalf("采集失败时不该凭空产生会话，实际 %d", online)
	}
}

func collectorStatusOf(c *collector) (bool, string, int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastErr == "", c.lastErr, c.lastOK
}

// 一键部署会重写配置（连带 [cli] 密码）。缓存的凭据失效后必须重新读配置，
// 否则每一轮都用坏密码重试，页面永远是 0 个在线——这正是实机踩到的现象。
func TestCollectorReloadsCLIAfterFailure(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "accel-ppp.conf")
	writeTestFile(t, conf, "[cli]\ntcp=127.0.0.1:2001\npassword=old\n")

	c := newCollector(conf, time.Second, t.TempDir(), NewSessionStore(time.Minute, nil))
	var seen []string
	c.run = func(cli accelCLI) (string, error) {
		seen = append(seen, cli.Password)
		if cli.Password == "old" {
			return "", errors.New("invalid password")
		}
		return " ifname | username | calling-sid | ip | type | comp | state | uptime \n" +
			"--------+----------+-------------+----+------+------+-------+--------\n" +
			" ppp0   | admin    | 1.2.3.4     | 192.168.100.2 | sstp | | active | 00:00:01 \n", nil
	}
	c.Poll() // 用旧密码失败，缓存被清
	writeTestFile(t, conf, "[cli]\ntcp=127.0.0.1:2001\npassword=new\n")
	c.Poll() // 应当重新读配置并成功

	if len(seen) != 2 || seen[0] != "old" || seen[1] != "new" {
		t.Fatalf("第二次应改用配置里的新密码，实际调用序列 %v", seen)
	}
	if online, _, _ := c.sessions.Totals(); online != 1 {
		t.Fatalf("配置更新后应当采到 1 个会话，实际 %d", online)
	}
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}
