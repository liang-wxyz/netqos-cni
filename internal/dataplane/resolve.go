package dataplane

import (
	"fmt"

	"github.com/vishvananda/netlink"
)

// checkVeth 只核对查询结果，不访问内核。Pod 端 2: eth0@if17 必须反向对应
// 宿主机 17: vethXXX@if2。MAC 可能在创建期间变化，不参与配对。
func checkVeth(dev, bridge netlink.Link, name string, hostIndex, podIndex int) error {
	a := dev.Attrs()
	if dev.Type() != "veth" || a.Name != name || hostIndex <= 0 || podIndex <= 0 ||
		a.Index != hostIndex || a.ParentIndex != podIndex || a.NetNsID < 0 {
		return fmt.Errorf("expected %d: %s@if%d across netns, got %d: %s@if%d type=%s netnsid=%d",
			hostIndex, name, podIndex, a.Index, a.Name, a.ParentIndex, dev.Type(), a.NetNsID)
	}
	if bridge.Type() != "bridge" || bridge.Attrs().Name != "cni0" ||
		a.MasterIndex <= 0 || a.MasterIndex != bridge.Attrs().Index {
		return fmt.Errorf("expected %s on bridge cni0, got master=%d cni0=%d type=%s",
			name, a.MasterIndex, bridge.Attrs().Index, bridge.Type())
	}
	return nil
}
