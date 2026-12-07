package vpn

// 服务端 VPN 入口的持久化：conf/vpn_services.json
//
// 页面上的「启用」只改这里 + 调 Relay().Start()，两个动作要么都成功要么都不做，
// 免得出现「页面显示已启用、实际没在监听」这种最难查的状态。

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"ehang.io/nps/lib/common"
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

// Save 写入配置并立即生效。Enabled 为 false 时只停监听、保留配置。
//
// 判定统一走 evaluate()，与 Restore 共用同一份判据：两边各判各的，就会出现
// 「页面显示已启用、实际没在监听」这种最难查的状态。
//
// 顺序是「先切监听，再落盘」：监听起不来就不动配置，页面不会显示成已启用。
// 落盘失败则用 restore 把内存和监听一起还原——只还原内存的话端口已经被关掉，
// 页面却还写着「已启用」。
//
// mode 决定数据面归谁：中继由 nps 监听公网端口（守护进程可以在别的机器上），
// 直连则由守护进程自己占公网端口，nps 只做配置与状态，不碰数据面。
func (s *ServiceStore) Save(protocol string, ports []RelayPort, enabled bool, mode string) error {
	svc := RelayService{
		Protocol:  strings.ToLower(strings.TrimSpace(protocol)),
		Enabled:   enabled,
		Mode:      NormalizeMode(mode),
		Ports:     append([]RelayPort(nil), ports...),
		UpdatedAt: time.Now().Unix(),
	}
	o := evaluate(svc)
	if !o.Known {
		// 协议已从表里消失（例如 0.34 移除的 shadowsocks）：启停都拒绝，
		// 写进一条 Restore 下次又要删掉的配置没有意义
		return errors.New(o.Block)
	}
	if enabled {
		if !o.Runnable() {
			return errors.New(o.Block)
		}
		if o.Conflict != "" {
			return errors.New(o.Conflict)
		}
	}
	// 判定层给的才是最终形态（直连时清掉了 target），按它落盘
	svc.Ports = o.Ports
	svc.Mode = o.Mode

	s.mu.Lock()
	previous, had := s.services[svc.Protocol]
	s.mu.Unlock()

	if enabled && o.Mode == ModeRelay {
		if err := Relay().Start(svc.Protocol, svc.Ports); err != nil {
			return err
		}
	} else {
		Relay().Stop(svc.Protocol)
	}

	s.set(svc)
	if err := s.persist(); err != nil {
		s.restore(svc.Protocol, previous, had)
		return err
	}
	if enabled && o.Mode == ModeDirect {
		logs.Info("vpn service %s is in direct mode: the daemon itself owns port(s) %s, nps does not relay it",
			svc.Protocol, relayPortsText(svc.Ports))
	}
	return nil
}

// set 覆盖一条入口。要不要落盘由调用方决定。
func (s *ServiceStore) set(svc RelayService) {
	s.mu.Lock()
	s.services[svc.Protocol] = svc
	s.mu.Unlock()
}

// drop 删掉一条入口，同样由调用方负责落盘
func (s *ServiceStore) drop(protocol string) {
	s.mu.Lock()
	delete(s.services, protocol)
	s.mu.Unlock()
}

// restore 把内存与监听一起还原到改动前的状态。
// 只还原内存是不够的：Save 已经把监听切到新状态了，页面会显示「已启用」而端口没人应答。
func (s *ServiceStore) restore(protocol string, previous RelayService, had bool) {
	if had {
		s.set(previous)
	} else {
		s.drop(protocol)
	}
	apply(protocol, previous, had)
}

// apply 把监听切到 svc 描述的状态。落盘失败时也用它把监听切回去。
// had 为 false 表示改动前没有这条入口，此时无论 previous 长什么样都要停掉监听。
func apply(protocol string, svc RelayService, had bool) {
	if had && svc.Enabled && NormalizeMode(svc.Mode) == ModeRelay {
		if err := Relay().Start(protocol, svc.Ports); err != nil {
			logs.Error("vpn services: cannot re-apply %s after a failed save: %v", protocol, err)
		}
		return
	}
	Relay().Stop(protocol)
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
	s.mu.Lock()
	previous, had := s.services[protocol]
	delete(s.services, protocol)
	s.mu.Unlock()

	Relay().Stop(protocol)
	if err := s.persist(); err != nil {
		// 落盘失败要把内存和监听一起放回去：否则这条入口从页面上消失，
		// 重启后又凭空回来，而它对应的服务已经被停掉了
		s.restore(protocol, previous, had)
		return err
	}
	return nil
}

// Restore 在进程启动时把标记为 enabled 的入口重新拉起来。
// 端口被别的程序占了只打日志：一个 VPN 入口起不来不该拖住整个 nps。
//
// 判定与 Save 共用 evaluate()，差别只在「不成立时怎么办」：
// Save 把原因抛回页面让用户改，Restore 只能记日志并把配置改成停用——
// 不改的话每次启动都去抢同一个端口、报同一遍错，页面还一直显示「已启用」。
func (s *ServiceStore) Restore() {
	// dirty 表示内存里的表被改过（有入口被判定为不该启用），收尾时统一落盘
	dirty := false
	for _, svc := range s.List() {
		o := evaluate(svc)
		if !o.Known {
			// 协议已经从表里消失（例如 0.34 移除的 shadowsocks）：留着只会让页面
			// 渲染出一行没有名字的协议，点启用还只会报「不支持」
			logs.Warn("vpn services: %s is no longer supported, dropping its config", svc.Protocol)
			s.drop(svc.Protocol)
			dirty = true
			continue
		}
		if !svc.Enabled {
			continue
		}
		switch {
		case !o.Runnable():
			// 配置来自更早的版本（0.36.0 允许给 IKEv2 点启用），不关掉的话每次启动
			// 都去抢 UDP 500（本机 IKE 服务占着）并报 bind 失败，页面却还显示「已启用」
			logs.Warn("vpn services: %s cannot be started in %s mode, disabling it: %s",
				svc.Protocol, o.Mode, o.Block)
			svc.Enabled = false
			svc.Mode = o.Mode
			svc.Ports = o.Ports
			svc.UpdatedAt = time.Now().Unix()
			s.set(svc)
			Relay().Stop(svc.Protocol)
			dirty = true
		case o.Mode == ModeDirect:
			// 直连：nps 不碰数据面，唯一要做的是清掉升级前残留的中继监听
			Relay().Stop(svc.Protocol)
			if o.Conflict != "" {
				// 守护进程绑不上被 nps 占着的端口，页面上会一直是「没在监听」
				logs.Error("vpn services: %s is in direct mode but its port conflicts with nps: %s",
					svc.Protocol, o.Conflict)
			}
		case o.Conflict != "":
			// 配置改过（比如又把 https_proxy_port 打开了）时不能静默抢端口
			logs.Error("vpn services: %s is enabled but cannot start: %s", svc.Protocol, o.Conflict)
		default:
			if err := Relay().Start(o.Protocol, o.Ports); err != nil {
				logs.Error("vpn services: cannot restore %s: %v", o.Protocol, err)
			}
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
