package dataplane

import (
	"fmt"
	"os"
	"testing"

	"netqos-cni/internal/dataplane/peer"
)

// 节点上按需只读验证，不加载 BPF。普通用户可用 sysfs 对照宿主机查询。
// 另给出对应的 Pod netns 路径时，连同 CNI 实际使用的查询一起验证。
func TestResolveLinux(t *testing.T) {
	name := os.Getenv("NETQOS_TEST_VETH")
	if name == "" {
		t.Skip("set NETQOS_TEST_VETH to a host veth on cni0")
	}
	read := func(field string) int {
		t.Helper()
		data, err := os.ReadFile("/sys/class/net/" + name + "/" + field)
		if err != nil {
			t.Fatal(err)
		}
		var index int
		if _, err := fmt.Sscan(string(data), &index); err != nil {
			t.Fatal(err)
		}
		return index
	}
	host, pod := read("ifindex"), read("iflink")
	if path := os.Getenv("NETQOS_TEST_NETNS"); path != "" {
		p, h, err := peer.Lookup(path, "eth0")
		if err != nil || p != pod || h != host {
			t.Fatalf("Pod %d: eth0@if%d, host %d: %s@if%d, err=%v", p, h, host, name, pod, err)
		}
	}
	if err := ResolveVeth(name, host, pod); err != nil {
		t.Fatal(err)
	}
	if ResolveVeth(name, host, pod+1) == nil || ResolveVeth(name, host+1, pod) == nil {
		t.Fatal("accepted mismatched veth indexes")
	}
	t.Logf("verified %d: %s@if%d on cni0", host, name, pod)
}
