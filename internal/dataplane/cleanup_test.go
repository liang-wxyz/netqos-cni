package dataplane

import (
	"errors"
	"netqos-cni/bpf"
	"testing"
)

// TestDeleteInterface 用三张内存 Map 模拟单个接口回收。这里不加载 eBPF，
// 不验证 Agent 退出后内核对象是否残留，也不负责验证 TCX Link 的关闭。
func TestDeleteInterface(t *testing.T) {
	cfg := &fakeMap[bpf.NetqosQosCfg]{data: map[uint32]bpf.NetqosQosCfg{8: {}, 9: {}}}
	state := &fakeMap[bpf.NetqosQosState]{data: map[uint32]bpf.NetqosQosState{8: {}, 9: {}}}
	stats := &fakeMap[[]bpf.NetqosQosStats]{data: map[uint32][]bpf.NetqosQosStats{8: nil, 9: nil}}
	m := Maps{cfg: cfg, state: state, stats: stats}
	// 第一次只让删除统计项失败。配置和时间表中应只剩接口 9，统计仍有两项。
	stats.deleteErr = errors.New("busy")
	if err := m.DeleteInterface(8); !errors.Is(err, stats.deleteErr) {
		t.Fatalf("lost stats error %v", err)
	}
	if len(cfg.data) != 1 || len(state.data) != 1 || len(stats.data) != 2 {
		t.Fatal("wrong partial state")
	}
	// 解除故障后重试，再重复删除一次。两次都应成功，且接口 9 的三项都保留。
	stats.deleteErr = nil
	for range 2 {
		if err := m.DeleteInterface(8); err != nil {
			t.Fatal(err)
		}
	}
	_, c := cfg.data[9]
	_, s := state.data[9]
	_, a := stats.data[9]
	if !c || !s || !a || len(stats.data) != 1 {
		t.Fatal("wrong interface cleaned")
	}
}
