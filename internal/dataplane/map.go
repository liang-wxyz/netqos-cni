package dataplane

import (
	"errors"
	"fmt"

	"netqos-cni/bpf"

	"github.com/cilium/ebpf"
)

// 以下都是map的最小单元结构体，额外加一层中间层
// Config 是调用方使用的接口策略，读写 Map 时再与 bpf2go 生成的结构体转换。
type Config struct {
	RateBytesPerSec uint64 // 字节/秒，0 表示不限速。100M 对应 12_500_000。
	DelayNs         uint64 // 固定延迟，单位纳秒，0 表示不注入延迟。
}

// State 是 eBPF 调度时间表的只读快照。
type State struct {
	NextAvailableNs uint64 // 单调时钟下下一包可用的时刻，不含额外固定延迟。
}

// Stats 是一个 ifindex 在所有 CPU 上的累计异常计数。
type Stats struct {
	CASFailed    uint64 // 耗尽 CAS 重试次数的包数
	HorizonDrops uint64 // 因预计等待时间超过上限而丢弃的包数
	TstampFailed uint64 // 写入 skb 时间戳失败的包数
}

// 只列出本模块用到的 *ebpf.Map 方法，便于在 Windows 上用内存替身测试。
type mapHandle interface {
	Update(key, value any, flags ebpf.MapUpdateFlags) error
	Lookup(key, valueOut any) error
	Delete(key any) error
}

// Maps 借用同一次加载得到的三个内核 Map 句柄，不保存策略副本，也不负责关闭句柄。
type Maps struct {
	cfg   mapHandle // Go 写入策略，eBPF 按 ifindex 查询。
	state mapHandle // eBPF 推进时间表，Go 在解除策略时清理。
	stats mapHandle // eBPF 按 CPU 记数，Go 读取并汇总。
}



// NewMaps 在 LoadNetqosObjects 成功后调用，传入 &objs.NetqosMaps，返回 Maps 的句柄
func NewMaps(raw *bpf.NetqosMaps) (*Maps, error) {
	if raw == nil || raw.QosCfgMap == nil || raw.QosStateMap == nil || raw.QosStatsMap == nil {
		return nil, errors.New("netqos maps are not loaded")
	}
	return &Maps{cfg: raw.QosCfgMap, state: raw.QosStateMap, stats: raw.QosStatsMap}, nil
}

// UpdateConfig 新增或覆盖策略。改速时保留已有时间表和统计。
func (m *Maps) UpdateConfig(ifindex uint32, cfg Config) error {
	if ifindex == 0 {
		return errors.New("ifindex must be positive")
	}
	if cfg == (Config{}) {
		return errors.New("empty policy: use DeleteConfig to remove it")
	}
	value := bpf.NetqosQosCfg{RateBytesPerSec: cfg.RateBytesPerSec, DelayNs: cfg.DelayNs}
	return m.cfg.Update(ifindex, value, ebpf.UpdateAny)
}

// LookupConfig 读回内核中的实际策略。未配置时返回 ebpf.ErrKeyNotExist。
func (m *Maps) LookupConfig(ifindex uint32) (Config, error) {
	var value bpf.NetqosQosCfg
	if err := m.cfg.Lookup(ifindex, &value); err != nil {
		return Config{}, err
	}
	return Config{RateBytesPerSec: value.RateBytesPerSec, DelayNs: value.DelayNs}, nil
}

// DeleteConfig 先移除策略，再清理时间表。允许重复删除，保留接口统计。
// 两次删除并非原子操作，调用方需串行处理同一接口的策略变更。
func (m *Maps) DeleteConfig(ifindex uint32) error {
	if err := m.cfg.Delete(ifindex); err != nil && !errors.Is(err, ebpf.ErrKeyNotExist) {
		return fmt.Errorf("delete config for ifindex %d: %w", ifindex, err)
	}
	if err := m.state.Delete(ifindex); err != nil && !errors.Is(err, ebpf.ErrKeyNotExist) {
		return fmt.Errorf("delete state for ifindex %d: %w", ifindex, err)
	}
	return nil
}

// DeleteInterface 仅用于解除挂载后的实例回收，比 DeleteConfig 多清理统计。
// 删除部分成功时可重试，调用方在全部成功前保留该 ifindex 的归属记录。
func (m *Maps) DeleteInterface(ifindex uint32) error {
	if ifindex == 0 {
		return errors.New("ifindex must be positive")
	}
	if err := m.DeleteConfig(ifindex); err != nil {
		return err
	}
	if err := m.stats.Delete(ifindex); err != nil && !errors.Is(err, ebpf.ErrKeyNotExist) {
		return fmt.Errorf("delete stats for ifindex %d: %w", ifindex, err)
	}
	return nil
}

// LookupState 查询时间表。首个限速包到达前可能还没有对应条目。
func (m *Maps) LookupState(ifindex uint32) (State, error) {
	var value bpf.NetqosQosState
	if err := m.state.Lookup(ifindex, &value); err != nil {
		return State{}, err
	}
	return State{NextAvailableNs: value.T_last}, nil
}

// LookupStats 通过切片指针让库按 possible CPU 数量分配空间，再逐项求和。
func (m *Maps) LookupStats(ifindex uint32) (Stats, error) {
	var perCPU []bpf.NetqosQosStats
	err := m.stats.Lookup(ifindex, &perCPU)
	if errors.Is(err, ebpf.ErrKeyNotExist) {
		// C 端在第一次异常时才创建统计项。
		return Stats{}, nil
	}
	if err != nil {
		return Stats{}, err
	}
	var total Stats
	for _, cpu := range perCPU {
		total.CASFailed += cpu.CasFailed
		total.HorizonDrops += cpu.HorizonDrops
		total.TstampFailed += cpu.TstampFailed
	}
	return total, nil
}
