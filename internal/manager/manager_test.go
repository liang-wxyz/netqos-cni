package manager

import (
	"errors"
	"sync"
	"testing"

	"netqos-cni/internal/ipc"
	"netqos-cni/internal/state"
)

type fakeLink struct {
	index, closed int
	infoErr       error
}

func (l *fakeLink) Close() error          { l.closed++; return nil }
func (l *fakeLink) IfIndex() (int, error) { return l.index, l.infoErr }

// 模拟宿主机设备、内存 Link 和速率表，真实设备字段的核验另见 dataplane/resolve_test.go。
type fakeDevice struct {
	index                       int
	resolveCalls, failResolveAt int
	links                       []*fakeLink
	rates                       map[int]uint64
	applyCalls                  int
	applyErr, clearErr          error
}

func (f *fakeDevice) Resolve(name string, hostIndex, podIndex int) error {
	f.resolveCalls++
	if f.resolveCalls == f.failResolveAt || hostIndex != f.index || podIndex != 2 {
		return errors.New("veth mismatch")
	}
	return nil
}
func (f *fakeDevice) Attach(index int) (state.Link, error) {
	l := &fakeLink{index: index}
	f.links = append(f.links, l)
	return l, nil
}
func (f *fakeDevice) Apply(i int, rate uint64) error {
	f.applyCalls++
	if f.rates == nil {
		f.rates = make(map[int]uint64)
	}
	f.rates[i] = rate
	return f.applyErr
}
func (f *fakeDevice) Clear(i int) error {
	if f.clearErr != nil {
		return f.clearErr
	}
	delete(f.rates, i)
	return nil
}

func sample() ipc.Request {
	return ipc.Request{Command: "ADD", ContainerID: "A", IfName: "eth0", PodName: "demo", PodUID: "uid-A", HostVeth: "vethA", HostIfIndex: 8, PodIfIndex: 2}
}

// 首次不匹配禁止挂载，挂载后的复查失败则回滚，均不得写策略或保留接入记录。
func TestResolveFailure(t *testing.T) {
	for _, at := range []int{1, 2} {
		f := &fakeDevice{index: 8, failResolveAt: at}
		m := New(f, 12500000)
		if err := m.Handle(sample()); err == nil {
			t.Fatalf("accepted lookup failure at %d", at)
		}
		if f.applyCalls != 0 || m.table.Owner(8) != nil || len(m.table.All()) != 0 ||
			len(f.links) != at-1 || (at == 2 && f.links[0].closed != 1) {
			t.Fatalf("leaked state at %d: %+v", at, f)
		}
	}
}

// 人工并发重放同一请求。ADD 只允许一次成功，DEL 每次都应成功。
func TestConcurrentDuplicateEvents(t *testing.T) {
	f := &fakeDevice{index: 8}
	m := New(f, 12500000)
	replay := func(req ipc.Request) []error {
		results := make([]error, 16)
		var wg sync.WaitGroup
		for i := range results {
			wg.Go(func() { results[i] = m.Handle(req) })
		}
		wg.Wait()
		return results
	}

	successes := 0
	for _, err := range replay(sample()) {
		if err == nil {
			successes++
		} else if err.Error() != "attachment already exists" {
			t.Fatalf("unexpected ADD error: %v", err)
		}
	}
	if successes != 1 || len(f.links) != 1 || f.applyCalls != 1 || f.rates[8] != 12500000 {
		t.Fatalf("ADD successes=%d links=%d applies=%d rates=%v", successes, len(f.links), f.applyCalls, f.rates)
	}

	for _, err := range replay(ipc.Request{Command: "DEL", ContainerID: "A", IfName: "eth0"}) {
		if err != nil {
			t.Fatal(err)
		}
	}
	if f.links[0].closed != 1 || len(f.rates) != 0 || len(m.table.All()) != 0 {
		t.Fatal("duplicate cleanup or residual state")
	}
}

// 旧实例 A 使用索引 8。同名新实例 B 分别模拟复用 8 和分到新索引 9。
// A 的 DEL 在 B 生效之后才到，清理结果应保留 B 的 Link 和策略。
func TestLateDel(t *testing.T) {
	for _, index := range []int{8, 9} {
		f := &fakeDevice{index: 8}
		m := New(f, 12500000)
		a := sample()
		if err := m.Handle(a); err != nil {
			t.Fatal(err)
		}
		b := a
		b.ContainerID, b.PodUID = "B", "uid-B"
		if err := m.Handle(b); err == nil {
			t.Fatal("allowed takeover of live interface")
		}
		// 换名字也不能抢占，读不到旧 Link 状态时同样保留旧实例。
		b.HostVeth = "vethB"
		if err := m.Handle(b); err == nil {
			t.Fatal("renamed live interface taken over")
		}
		f.links[0].infoErr = errors.New("link info unavailable")
		if err := m.Handle(b); !errors.Is(err, f.links[0].infoErr) || f.links[0].closed != 0 || f.rates[8] == 0 {
			t.Fatalf("old attachment not protected: %v", err)
		}
		f.links[0].infoErr = nil
		if index == 8 {
			// 旧 veth 已删除，FD 仍打开，模拟内核返回 ifindex=0。
			f.links[0].index = 0
		}
		f.index, b.HostIfIndex = index, index
		if err := m.Handle(b); err != nil {
			t.Fatal(err)
		}
		if err := m.Handle(ipc.Request{Command: "DEL", ContainerID: "A", IfName: "eth0"}); err != nil {
			t.Fatal(err)
		}
		if err := m.Handle(ipc.Request{Command: "DEL", ContainerID: "B", IfName: "eth0", PodUID: "uid-A"}); err == nil {
			t.Fatal("ignored UID conflict")
		}
		if len(f.rates) != 1 || f.rates[index] != 12500000 || f.links[0].closed != 1 || f.links[1].closed != 0 {
			t.Fatal("wrong owner after late DEL")
		}
		if err := m.Close(); err != nil || len(f.rates) != 0 || f.links[1].closed != 1 {
			t.Fatal("failed to release active interface")
		}
	}
}

// 模拟首次 Apply 失败，回滚又卡在 Clear。后续 DEL 应继续清表，避免重复关闭 Link。
func TestCleanupRetry(t *testing.T) {
	f := &fakeDevice{index: 8, applyErr: errors.New("apply"), clearErr: errors.New("clear")}
	m := New(f, 12500000)
	if err := m.Handle(sample()); !errors.Is(err, f.applyErr) || !errors.Is(err, f.clearErr) {
		t.Fatalf("lost error %v", err)
	}
	if f.links[0].closed != 1 || m.table.Owner(8) == nil {
		t.Fatal("cleanup not retained")
	}
	f.clearErr = nil
	if err := m.Handle(ipc.Request{Command: "DEL", ContainerID: "A", IfName: "eth0"}); err != nil {
		t.Fatal(err)
	}
	if f.links[0].closed != 1 || m.table.Owner(8) != nil || len(f.rates) != 0 {
		t.Fatal("retry failed")
	}
}
