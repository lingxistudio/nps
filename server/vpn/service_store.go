package vpn

// 服务端 VPN 入口的持久化：conf/vpn_services.json
//
// 页面上的「启用」只改这里 + 调 Relay().Start()，两个动作要么都成功要么都不做，
// 免得出现「页面显示已启用、实际没在监听」这种最难查的状态。

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"ehang.io/nps/lib/common"
	"github.com/astaxie/beego"
	"github.com/astaxie/beego/logs"
)

const servicesFileName = "vpn_services.json"

// ServiceStore 是已保存的 VPN 入口表。key 是协议名。
type ServiceStore struct {
	mu       sync.Mutex
	path     string
	services map[string]RelayService
}

var (
	services     *ServiceStore
	servicesOnce sync.Once
)

// GetServices 返回全局服务表（首次调用时从磁盘加载）
func GetServices() *ServiceStore {
	servicesOnce.Do(func() {
		services = NewServiceStore(filepath.Join(common.GetRunPath(), "conf", servicesFileName))
	})
	return services
}

// NewServiceStore 载入指定文件；文件不存在等同空表，不报错
func NewServiceStore(path string) *ServiceStore {
	s := &ServiceStore{path: path, services: make(map[string]RelayService)}
	data, err := os.ReadFile(path)
	if err != nil {
		return s
	}
	var list []RelayService
	// 用记事本改过的 JSON 会带 UTF-8 BOM，直接 unmarshal 会把整张表丢掉，
	// 表现成「重启后所有 VPN 入口都没了」
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	if err := json.Unmarshal(data, &list); err != nil {
		logs.Warn("vpn services: %s is not readable, starting empty: %v", path, err)
		return s
	}
	for _, svc := range list {
		name := strings.ToLower(strings.TrimSpace(svc.Protocol))
		if name == "" {
			continue
		}
		svc.Protocol = name
		s.services[name] = svc
	}
	return s
}

// List 按协议名排序返回，页面直接 range
func (s *ServiceStore) List() []RelayService {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]RelayService, 0, len(s.services))
	for _, svc := range s.services {
		svc.Ports = append([]RelayPort(nil), svc.Ports...)
		out = append(out, svc)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Protocol < out[j].Protocol })
	return out
}

// Get 取单个协议的服务配置
func (s *ServiceStore) Get(protocol string) (RelayService, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	svc, ok := s.services[strings.ToLower(strings.TrimSpace(protocol))]
	return svc, ok
}

// npsOwnPorts 列出 nps 自己已经在监听的端口。VPN 入口跟它们撞上就会「页面显示已启用、
// 但流量被 nps 自己的域名代理 / 后台接管」，Windows 上两边还能双双 bind 成功，
// 是最难查的一类故障，所以在启用前就拦下来。
func npsOwnPorts() map[int]string {
	out := make(map[int]string)
	add := func(key, label string, extra int) {
		v := strings.TrimSpace(beego.AppConfig.String(key))
		if v == "" {
			return
		}
		base, err := strconv.Atoi(v)
		if err != nil || base <= 0 {
			return
		}
		for i := 0; i <= extra; i++ {
			out[base+i] = label
		}
	}
	add("web_port", "后台管理 web_port", 0)
	add("http_proxy_port", "域名代理 http_proxy_port", 0)
	add("https_proxy_port", "域名代理 https_proxy_port", 0)
	add("bridge_port", "客户端接入 bridge_port", 0)
	// p2p 会占用 p2p_port ~ p2p_port+2 三个 UDP 端口
	add("p2p_port", "p2p_port", 2)
	return out
}

// checkOwnPorts 在真正监听前拦掉与 nps 自身端口冲突的入口。
// 提示必须给出两条都能立刻照做的路：改端口，或者把占用它的那项配置留空。
// 只说「端口冲突」的话，用户不知道该去改哪一行。
func checkOwnPorts(protocol string, ports []RelayPort) error {
	own := npsOwnPorts()
	for _, p := range ports {
		if label, ok := own[p.Port]; ok {
			suggest := p.Port + 1000
			if suggest > 65535 {
				suggest = p.Port - 1000
			}
			return fmt.Errorf("%s 想监听 %d，但这个端口已被 nps 自己占用（%s）。"+
				"两种改法选一种：① 把上面那个端口改成 %d（客户端就连 你的域名:%d）；"+
				"② 把配置里的 %s 留空并重启 nps",
				protocol, p.Port, label, suggest, suggest, label)
		}
	}
	return nil
}

// Save 写入配置并立即生效。Enabled 为 false 时只停监听、保留配置。
// 监听起不来就把配置回滚到磁盘上的旧值，页面不会显示成已启用。
//
// mode 决定数据面归谁：中继由 nps 监听公网端口（守护进程可以在别的机器上），
// 直连则由守护进程自己占公网端口，nps 只做配置与状态，不碰数据面。
func (s *ServiceStore) Save(protocol string, ports []RelayPort, enabled bool, mode string) error {
	protocol = strings.ToLower(strings.TrimSpace(protocol))
	mode = NormalizeMode(mode)
	if p, ok := Lookup(protocol); !ok {
		return errors.New("unsupported vpn protocol: " + protocol)
	} else if enabled {
		if mode == ModeDirect && !CanDirect(p) {
			return errors.New(directBlockReason(p))
		}
		if mode == ModeRelay && !CanRelay(p) {
			return errors.New(relayBlockReason(p))
		}
	}
	if enabled {
		// 直连时端口由守护进程绑，但撞上 nps 自己的端口一样会「页面显示已启用、
		// 实际流量被 nps 的域名代理接管」，所以两种情况都要拦
		if err := checkOwnPorts(protocol, ports); err != nil {
			return err
		}
	}
	if mode == ModeDirect {
		// 直连时「转发到」没有意义：多留一个 target 只会让人以为还在中继
		for i := range ports {
			ports[i].Target = ""
		}
	}
	s.mu.Lock()
	previous, had := s.services[protocol]
	s.mu.Unlock()

	svc := RelayService{
		Protocol:  protocol,
		Enabled:   enabled,
		Mode:      mode,
		Ports:     append([]RelayPort(nil), ports...),
		UpdatedAt: time.Now().Unix(),
	}
	if enabled && mode == ModeRelay {
		if err := Relay().Start(protocol, svc.Ports); err != nil {
			return err
		}
	} else {
		Relay().Stop(protocol)
	}

	s.mu.Lock()
	s.services[protocol] = svc
	s.mu.Unlock()
	if err := s.persist(); err != nil {
		// 落盘失败要把内存与监听一起还原，否则重启后配置凭空消失
		if enabled && mode == ModeRelay {
			Relay().Stop(protocol)
		}
		s.mu.Lock()
		if had {
			s.services[protocol] = previous
		} else {
			delete(s.services, protocol)
		}
		s.mu.Unlock()
		return err
	}
	if enabled && mode == ModeDirect {
		logs.Info("vpn service %s is in direct mode: the daemon itself owns port(s) %s, nps does not relay it",
			protocol, relayPortsText(svc.Ports))
	}
	return nil
}

// relayPortsText 把端口列表拼成 "443, 500" 这样的串，只给日志用
func relayPortsText(ports []RelayPort) string {
	parts := make([]string, 0, len(ports))
	for _, p := range ports {
		parts = append(parts, strconv.Itoa(p.Port))
	}
	return strings.Join(parts, ", ")
}

// Remove 停掉监听并从表里删掉
func (s *ServiceStore) Remove(protocol string) error {
	protocol = strings.ToLower(strings.TrimSpace(protocol))
	Relay().Stop(protocol)
	s.mu.Lock()
	delete(s.services, protocol)
	s.mu.Unlock()
	return s.persist()
}

// Restore 在进程启动时把标记为 enabled 的入口重新拉起来。
// 端口被别的程序占了只打日志：一个 VPN 入口起不来不该拖住整个 nps。
func (s *ServiceStore) Restore() {
	// dirty 表示内存里的表被改过（有入口被判定为不该启用），收尾时统一落盘
	dirty := false
	for _, svc := range s.List() {
		if !svc.Enabled || len(svc.Ports) == 0 {
			continue
		}
		p, ok := Lookup(svc.Protocol)
		if !ok {
			// 协议表里已经没有这项（例如 0.34 移除的 shadowsocks）：留着只会每次启动都报错
			logs.Warn("vpn services: %s is no longer supported, dropping its config", svc.Protocol)
			s.mu.Lock()
			delete(s.services, svc.Protocol)
			s.mu.Unlock()
			dirty = true
			continue
		}
		if NormalizeMode(svc.Mode) == ModeDirect {
			// 直连模式 nps 不参与数据面，启动时唯一要做的是别留着升级前的中继监听
			Relay().Stop(svc.Protocol)
			if !CanDirect(p) {
				logs.Warn("vpn services: %s cannot run in direct mode, disabling it: %s", svc.Protocol, directBlockReason(p))
				svc.Enabled = false
				svc.UpdatedAt = time.Now().Unix()
				s.mu.Lock()
				s.services[svc.Protocol] = svc
				s.mu.Unlock()
				dirty = true
				continue
			}
			if err := checkOwnPorts(svc.Protocol, svc.Ports); err != nil {
				// 守护进程绑不上被 nps 占着的端口，页面上会一直是「没在监听」
				logs.Error("vpn services: %s is in direct mode but its port conflicts with nps: %v", svc.Protocol, err)
			}
			continue
		}
		if !CanRelay(p) {
			// 0.36.0 时这些协议还能点「启用」，配置文件里可能留着 enabled=true。
			// 不在这里关掉的话，每次启动都会去抢 UDP 500/4500 并报 bind 失败，
			// 而页面又显示「已启用」—— 用户只能理解成程序坏了。
			logs.Warn("vpn services: %s cannot be relayed by nps, disabling it: %s", svc.Protocol, relayBlockReason(p))
			svc.Enabled = false
			svc.UpdatedAt = time.Now().Unix()
			s.mu.Lock()
			s.services[svc.Protocol] = svc
			s.mu.Unlock()
			Relay().Stop(svc.Protocol)
			dirty = true
			continue
		}
		if err := checkOwnPorts(svc.Protocol, svc.Ports); err != nil {
			// 配置改过（比如又把 https_proxy_port 打开了）时不能静默抢端口
			logs.Error("vpn services: %s is enabled but cannot start: %v", svc.Protocol, err)
			continue
		}
		if err := Relay().Start(svc.Protocol, svc.Ports); err != nil {
			logs.Error("vpn services: cannot restore %s: %v", svc.Protocol, err)
		}
	}
	if dirty {
		if err := s.persist(); err != nil {
			logs.Error("vpn services: cannot write back disabled entries: %v", err)
		}
	}
}

func (s *ServiceStore) persist() error {
	s.mu.Lock()
	list := make([]RelayService, 0, len(s.services))
	for _, svc := range s.services {
		list = append(list, svc)
	}
	s.mu.Unlock()
	sort.Slice(list, func(i, j int) bool { return list[i].Protocol < list[j].Protocol })

	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0755); err != nil {
		return err
	}
	return os.WriteFile(s.path, data, 0600)
}
