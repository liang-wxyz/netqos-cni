package dataplane

import (
	"fmt"

	"github.com/vishvananda/netlink"
)

// ResolveVeth 在宿主机查 veth 和 cni0，再与 CNI 从 Pod 端读到的两个序号交叉核对。
// hostIndex 用于挂载和查 Map。podIndex 只用于核验，多个 Pod 的 eth0 都可能是 2。
func ResolveVeth(name string, hostIndex, podIndex int) error {
	dev, err := netlink.LinkByName(name)
	if err != nil {
		return fmt.Errorf("lookup %s: %w", name, err)
	}
	bridge, err := netlink.LinkByName("cni0")
	if err != nil {
		return fmt.Errorf("lookup cni0: %w", err)
	}
	return checkVeth(dev, bridge, name, hostIndex, podIndex)
}
