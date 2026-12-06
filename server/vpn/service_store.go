package vpn

// 服务端 VPN 入口的持久化：conf/vpn_services.json
//
// 页面上的「启用」只改这里 + 调 Relay().Start()，两个动作要么都成功要么都不做，
// 免得出现「页面显示已启用、实际没在监听」这种最难查的状态。

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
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
// 监听起不来就把配置回滚到磁盘上的旧值，页面不会显示成已启用。
func (s *ServiceStore) Save(protocol string, ports []RelayPort, enabled bool) error {
	protocol = strings.ToLower(strings.TrimSpace(protocol))
	if p, ok := Lookup(protocol); !ok {
		return errors.New("unsupported vpn protocol: " + protocol)
	} else if enabled && !CanRelay(p) {
		// GRE / 原生 ESP 没有端口，用户态收不到报文，只能让守护进程直接绑公网
		return errors.New(p.Title + " 的数据面不是 TCP/UDP（GRE / 原生 ESP），nps 无法在服务端转发，请把服务端直接装在公网边界机上")
	}
	s.mu.Lock()
	previous, had := s.services[protocol]
	s.mu.Unlock()

	svc := RelayService{
		Protocol:  protocol,
		Enabled:   enabled,
		Ports:     append([]RelayPort(nil), ports...),
		UpdatedAt: time.Now().Unix(),
	}
	if enabled {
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
		if enabled {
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
	return nil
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
	for _, svc := range s.List() {
		if !svc.Enabled || len(svc.Ports) == 0 {
			continue
		}
		if err := Relay().Start(svc.Protocol, svc.Ports); err != nil {
			logs.Error("vpn services: cannot restore %s: %v", svc.Protocol, err)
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
