package controllers

// views 里写的 langtag 必须都在 languages.xml 里定义，否则页面会原样显示
// Missing language string "xxx"。加新页面时最容易漏这一步，这里静态校一遍。

import (
	"encoding/xml"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"ehang.io/nps/server/vpn"
)

var langtagPattern = regexp.MustCompile(`langtag=("([^"]*)"|'([^']*)')`)

type langFile struct {
	Application string `xml:"application"`
	Langs       []struct {
		Id string `xml:"id,attr"`
	} `xml:"lang"`
}

// 顶层这几个节点由 xml2json 直接当 key，视图里也会引用（如 langtag="application"）
var langBuiltinKeys = []string{"application", "default", "languages", "charts"}

func TestViewLangTagsDefined(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "static", "page", "languages.xml"))
	if err != nil {
		t.Fatalf("read languages.xml: %v", err)
	}
	var doc langFile
	if err := xml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse languages.xml: %v", err)
	}

	defined := make(map[string]bool, len(doc.Langs)+len(langBuiltinKeys))
	for _, key := range langBuiltinKeys {
		defined[key] = true
	}
	for _, l := range doc.Langs {
		if l.Id != "" {
			defined[strings.ToLower(l.Id)] = true
		}
	}
	if len(doc.Langs) == 0 {
		t.Fatal("no <lang id=...> found in languages.xml")
	}

	missing := map[string]string{}
	used := 0
	err = filepath.WalkDir(filepath.Join("..", "views"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".html") {
			return nil
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range langtagPattern.FindAllStringSubmatch(string(body), -1) {
			key := m[2]
			if key == "" {
				key = m[3]
			}
			// 模板变量与脚本里拼接的 key（word-' + row.Cnf.Compress + '）运行期才成
			// 形，静态检查没有意义
			if key == "" || strings.ContainsAny(key, "{{}+") || strings.Contains(key, "'") {
				continue
			}
			used++
			if !defined[strings.ToLower(key)] {
				missing[key] = filepath.ToSlash(path)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk views: %v", err)
	}
	if used == 0 {
		t.Fatal("no langtag found in views, check the pattern")
	}

	for key, file := range missing {
		t.Errorf("langtag %q in %s has no <lang id=%q> in languages.xml", key, file, key)
	}
}

// 隧道列表页的标题由 index/list.html 用 JS 拼出来：page-list + 去掉空白后的
// SetInfo 名字（冒号前那段）。这种 key 在模版里搜不到，只能按控制器反推，
// 漏一个页面上就会显示 Missing language string "page-listxxx"。
func TestTunnelListPageLangKeys(t *testing.T) {
	defined := readLangIDs(t)

	src, err := os.ReadFile("index.go")
	if err != nil {
		t.Fatalf("read index.go: %v", err)
	}
	setInfo := regexp.MustCompile(`s\.SetInfo\("([^"]*)"`)
	checked := 0
	for _, fn := range strings.Split(string(src), "func (s *IndexController)")[1:] {
		if !strings.Contains(fn, `s.display("index/list")`) {
			continue
		}
		m := setInfo.FindStringSubmatch(fn)
		if m == nil {
			t.Errorf("index/list 页面没有 SetInfo，标题会取不到语言串：%s", firstLine(fn))
			continue
		}
		name := strings.Join(strings.Fields(m[1]), "")
		if i := strings.IndexByte(name, ':'); i >= 0 {
			name = name[:i]
		}
		key := "page-list" + strings.ToLower(name)
		checked++
		if !defined[key] {
			t.Errorf("SetInfo(%q) 渲染 index/list，但 languages.xml 里没有 <lang id=%q>", m[1], key)
		}
	}
	if checked == 0 {
		t.Fatal("没有扫到任何 index/list 页面，检查 index.go 的写法")
	}
}

// 协议卡片与协议表里的标题/场景/说明都是词条 id（服务端拿不到当前语言），
// 少写一条，英文界面下就留一块空白。
func TestVpnProtocolLangKeys(t *testing.T) {
	defined := readLangIDs(t)
	for _, p := range vpn.Protocols() {
		check := func(key, field string) {
			if key == "" {
				t.Errorf("协议 %s 的 %s 缺少词条 id", p.Name, field)
				return
			}
			if !defined[strings.ToLower(key)] {
				t.Errorf("协议 %s 的 %s 引用了未定义的词条 %q", p.Name, field, key)
			}
		}
		check(p.TitleKey, "TitleKey")
		check(p.SceneKey, "SceneKey")
		for i, key := range p.NoteKeys {
			check(key, fmt.Sprintf("NoteKeys[%d]", i))
		}
		// BackendKey 允许为空：accel-pppd / strongSwan 是产品名，两种语言下写法一样
		if p.BackendKey != "" && !defined[strings.ToLower(p.BackendKey)] {
			t.Errorf("协议 %s 的 BackendKey 引用了未定义的词条 %q", p.Name, p.BackendKey)
		}
		if len(p.NoteKeys) != len(p.Notes) {
			t.Errorf("协议 %s 的 NoteKeys 有 %d 条、Notes 有 %d 条，英文界面会漏说明",
				p.Name, len(p.NoteKeys), len(p.Notes))
		}
	}
}

// 一键部署的步骤名与状态是模板里拼出来的 key（word-vpndeploystep{{.Key}}），
// 静态扫描抓不到。少一条，用户点下去只会看到一行 Missing language string。
func TestVpnDeployLangKeysDefined(t *testing.T) {
	defined := readLangIDs(t)
	for _, key := range vpn.DeployStepKeys() {
		want := "word-vpndeploystep" + key
		if !defined[want] {
			t.Errorf("部署步骤 %q 的词条 %q 未定义", key, want)
		}
	}
	for _, state := range vpn.DeployStepStates() {
		want := "word-vpndeploystepstate" + state
		if !defined[want] {
			t.Errorf("步骤状态 %q 的词条 %q 未定义", state, want)
		}
	}
	for _, state := range []string{vpn.DeployRunning, vpn.DeployOK, vpn.DeployFailed} {
		want := "word-vpndeploystate" + state
		if !defined[want] {
			t.Errorf("任务状态 %q 的词条 %q 未定义", state, want)
		}
	}
	// 本机不能部署时的原因也是拼出来的：info-vpnenv + 机器码
	for _, block := range []string{vpn.EnvNotLinux, vpn.EnvNotRoot, vpn.EnvNoSystemd, vpn.EnvNoBackend} {
		if block == "" {
			continue
		}
		want := "info-vpnenv" + block
		if !defined[want] {
			t.Errorf("环境限制 %q 的词条 %q 未定义", block, want)
		}
	}
}

func readLangIDs(t *testing.T) map[string]bool {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "static", "page", "languages.xml"))
	if err != nil {
		t.Fatalf("read languages.xml: %v", err)
	}
	var doc langFile
	if err := xml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse languages.xml: %v", err)
	}
	ids := make(map[string]bool, len(doc.Langs))
	for _, l := range doc.Langs {
		if l.Id != "" {
			ids[strings.ToLower(l.Id)] = true
		}
	}
	return ids
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return strings.TrimSpace(s)
}

// 不能中继的协议在页面上显示 info-vpnedge<协议名>。这个 key 是运行期拼出来的，
// 静态扫描 views 抓不到，漏了就会在「服务端 VPN」页原样显示 Missing language string。
func TestVpnEdgeHintKeysDefined(t *testing.T) {
	defined := readLangIDs(t)
	for _, p := range vpn.Protocols() {
		if vpn.CanRelay(p) {
			// 可中继的协议走启用表单那一支，页面不会引用这个 key
			continue
		}
		key := "info-vpnedge" + p.Name
		if !defined[key] {
			t.Errorf("协议 %s 的词条 %q 未定义，页面会显示 Missing language string", p.Name, key)
		}
	}
}
