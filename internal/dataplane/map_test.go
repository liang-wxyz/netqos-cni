package dataplane

import (
	"errors"
	"testing"

	"netqos-cni/bpf"

	"github.com/cilium/ebpf"
)

// 用内存模拟内核 Map，检查键值类型和删除失败后的状态。
type fakeMap[T any] struct {
	data      map[uint32]T
	deleteErr error
}

func (m *fakeMap[T]) Update(key, value any, flags ebpf.MapUpdateFlags) error {
	if flags != ebpf.UpdateAny {
		return errors.New("expected UpdateAny")
	}
	m.data[key.(uint32)] = value.(T)
	return nil
}

func (m *fakeMap[T]) Lookup(key, out any) error {
	v, ok := m.data[key.(uint32)]
	if !ok {
		return ebpf.ErrKeyNotExist
	}
	*out.(*T) = v
	return nil
}

func (m *fakeMap[T]) Delete(key any) error {
	if m.deleteErr != nil {
		return m.deleteErr
	}
	k := key.(uint32)
	if _, ok := m.data[k]; !ok {
		return ebpf.ErrKeyNotExist
	}
	delete(m.data, k)
	return nil
}

func TestPolicyLifecycle(t *testing.T) {
	cfg := &fakeMap[bpf.NetqosQosCfg]{data: make(map[uint32]bpf.NetqosQosCfg)}
	state := &fakeMap[bpf.NetqosQosState]{data: map[uint32]bpf.NetqosQosState{7: {T_last: 123}}}
	m := Maps{cfg: cfg, state: state}
	for _, want := range []Config{{RateBytesPerSec: 12_500_000}, {RateBytesPerSec: 1_250_000, DelayNs: 50_000_000}} {
		if err := m.UpdateConfig(7, want); err != nil {
			t.Fatal(err)
		}
		if got, err := m.LookupConfig(7); err != nil || got != want {
			t.Fatalf("config = %+v, err = %v", got, err)
		}
	}
	if m.UpdateConfig(7, Config{}) == nil || m.UpdateConfig(0, Config{DelayNs: 1}) == nil {
		t.Fatal("accepted invalid policy")
	}
	fail := errors.New("delete failed")
	cfg.deleteErr = fail
	if !errors.Is(m.DeleteConfig(7), fail) {
		t.Fatal("lost config deletion error")
	}
	if got, err := m.LookupState(7); err != nil || got.NextAvailableNs != 123 {
		t.Fatalf("state = %+v, err = %v", got, err)
	}
	cfg.deleteErr, state.deleteErr = nil, fail
	if !errors.Is(m.DeleteConfig(7), fail) {
		t.Fatal("lost state deletion error")
	}
	if _, err := m.LookupConfig(7); !errors.Is(err, ebpf.ErrKeyNotExist) {
		t.Fatalf("expected absent policy, got %v", err)
	}
	state.deleteErr = nil
	for range 2 {
		if err := m.DeleteConfig(7); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.LookupState(7); !errors.Is(err, ebpf.ErrKeyNotExist) {
		t.Fatalf("expected absent state, got %v", err)
	}
}

func TestLookupStats(t *testing.T) {
	cpus := make([]bpf.NetqosQosStats, 128)
	cpus[0] = bpf.NetqosQosStats{CasFailed: 1, HorizonDrops: 2}
	cpus[127] = bpf.NetqosQosStats{HorizonDrops: 3, TstampFailed: 4}
	m := Maps{stats: &fakeMap[[]bpf.NetqosQosStats]{data: map[uint32][]bpf.NetqosQosStats{7: cpus}}}
	want := Stats{CASFailed: 1, HorizonDrops: 5, TstampFailed: 4}
	if got, err := m.LookupStats(7); err != nil || got != want {
		t.Fatalf("stats = %+v, err = %v", got, err)
	}
	if got, err := m.LookupStats(8); err != nil || got != (Stats{}) {
		t.Fatalf("missing stats = %+v, err = %v", got, err)
	}
}
