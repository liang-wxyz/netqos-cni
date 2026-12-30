package dataplane

import (
	"errors"
	"fmt"
	"log"

	"netqos-cni/bpf"
	"netqos-cni/internal/state"

	"github.com/cilium/ebpf"
	"github.com/cilium/ebpf/link"
)

// Node 实现 manager.Backend，把 M1 的挂载和 Map 操作提供给 Manager。
// 一个 Agent 只加载一套程序和三张共享 Map，每个 veth 单独持有一个 Link。
type Node struct {
	objs bpf.NetqosObjects // 持有内核程序和 Map 的句柄，最终由 Node.Close 统一关闭。
	maps *Maps             // 借用 objs 中的三张 Map，封装按 ifindex 的读写。
}

// NewNode 在 Agent 启动时加载程序和 Map。收到首次 ADD 后才会调用 Attach 和 Apply。
func NewNode() (*Node, error) {
	n := new(Node)
	if err := bpf.LoadNetqosObjects(&n.objs, nil); err != nil {
		return nil, fmt.Errorf("load BPF: %w", err)
	}
	maps, err := NewMaps(&n.objs.NetqosMaps)
	if err != nil {
		return nil, errors.Join(err, n.objs.Close())
	}
	n.maps = maps
	// 这些 ID 标识本次加载的整张 Map，供 bpftool 查询。它们和网卡的 ifindex 无关。
	for _, m := range []*ebpf.Map{n.objs.QosCfgMap, n.objs.QosStateMap, n.objs.QosStatsMap} {
		if info, e := m.Info(); e == nil {
			if id, ok := info.ID(); ok {
				log.Printf("map=%s id=%d", info.Name, id)
			}
		}
	}
	return n, nil
}

func (n *Node) Resolve(name string, hostIndex, podIndex int) error {
	return ResolveVeth(name, hostIndex, podIndex)
}

type ingressLink struct{ link.Link }

// 查询旧 Link 自身，不能按可能已复用的 ifindex 反查一张新网卡来判断旧挂载。
func (l ingressLink) IfIndex() (int, error) {
	info, err := l.Info()
	if err != nil {
		return 0, err
	}
	tcx := info.TCX()
	if tcx == nil {
		return 0, errors.New("missing TCX link info")
	}
	return int(tcx.Ifindex), nil
}

// Attach 把同一个 EDT 程序挂到指定 veth 的 ingress。返回的 Link 由 Manager 保存，
// DEL 时通过 Close 精确解除这次挂载。此处不读取 Agent 的实例表，也不写策略。
func (n *Node) Attach(index int) (state.Link, error) {
	l, err := AttachIngress(index, n.objs.TcxNetqosEdt)
	if err != nil {
		return nil, fmt.Errorf("attach ifindex %d: %w", index, err)
	}
	if info, e := l.Info(); e == nil {
		log.Printf("attached ifindex=%d link_id=%d prog_id=%d", index, info.ID, info.Program)
	}
	return ingressLink{l}, nil
}

// Apply 写入并读回 qos_cfg_map[index]。时间表和统计由 eBPF 在处理包时按需更新。
// 配置读回正确只能确认内核保存的值，实际限速效果还要看跨节点吞吐。
func (n *Node) Apply(index int, rate uint64) error {
	cfg := Config{RateBytesPerSec: rate}
	key := uint32(index)
	if err := n.maps.UpdateConfig(key, cfg); err != nil {
		return fmt.Errorf("update ifindex %d: %w", index, err)
	}
	got, err := n.maps.LookupConfig(key)
	if err != nil {
		return fmt.Errorf("read ifindex %d: %w", index, err)
	}
	if got != cfg {
		return fmt.Errorf("ifindex %d: want %+v, got %+v", index, cfg, got)
	}
	log.Printf("configured ifindex=%d rate_Bps=%d delay_ns=%d", index, got.RateBytesPerSec, got.DelayNs)
	return nil
}

// Clear 在 Link 关闭后清理三张 Map 中该接口的条目，其他 Pod 仍使用同一套 Map。
func (n *Node) Clear(index int) error { return n.maps.DeleteInterface(uint32(index)) }

// Close 在 Agent 退出且 Manager 已完成清理后释放本进程持有的共享对象。
func (n *Node) Close() error { return n.objs.Close() }
