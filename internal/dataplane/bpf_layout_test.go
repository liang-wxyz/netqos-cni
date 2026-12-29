package dataplane

import (
	"testing"

	"netqos-cni/bpf"

	"github.com/cilium/ebpf"
)

// LoadNetqos 只解析嵌入的 ELF，不加载到内核，Windows 上也能检查挂载方向。
func TestIngressSpec(t *testing.T) {
	spec, err := bpf.LoadNetqos()
	if err != nil {
		t.Fatal(err)
	}
	prog := spec.Programs[bpf.NetqosProgTcxNetqosEdt]
	if prog == nil || prog.SectionName != "tcx/ingress" ||
		prog.Type != ebpf.SchedCLS || prog.AttachType != ebpf.AttachTCXIngress {
		t.Fatalf("expected a TCX ingress classifier, got %v", prog)
	}
}

// 核对统计 Map 的键和单个 CPU 的值，防止误用旧的数组版本。
func TestStatsMapLayout(t *testing.T) {
	spec, err := bpf.LoadNetqos()
	if err != nil {
		t.Fatal(err)
	}
	stats := spec.Maps[bpf.NetqosMapQosStatsMap]
	if stats == nil || stats.Type != ebpf.PerCPUHash || stats.KeySize != 4 ||
		stats.ValueSize != 24 || stats.MaxEntries != 1024 {
		t.Fatalf("unexpected qos_stats_map layout: %+v", stats)
	}
}
