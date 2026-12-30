// Package peer 只供 CNI 读取 Pod 端 veth，不依赖 Agent 的 BPF 对象。
package peer

import (
	"fmt"

	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netns"
	"golang.org/x/sys/unix"
)

// Lookup 相当于在 Pod 中看 ip link show eth0。
// 例如查出 2: eth0@if19，赋值podIndex=2，hostIndex=19
func Lookup(path, ifName string) (podIndex, hostIndex int, err error) {
	// 打开 Pod 网络命名空间
	ns, err := netns.GetFromPath(path)
	if err != nil {
		return 0, 0, fmt.Errorf("open Pod netns: %w", err)
	}
	defer ns.Close()

	// 创建一个用于查询 Pod netns内网卡的句柄
	// 库在创建路由 netlink socket 时临时切换线程的 netns，返回前恢复。
	h, err := netlink.NewHandleAt(ns, unix.NETLINK_ROUTE)
	if err != nil {
		return 0, 0, fmt.Errorf("open Pod netlink: %w", err)
	}
	defer h.Close()
	// 查询 eth0
	dev, err := h.LinkByName(ifName)
	if err != nil {
		return 0, 0, err
	}
	a := dev.Attrs()
	if dev.Type() != "veth" || a.Name != ifName || a.Index <= 0 || a.ParentIndex <= 0 || a.NetNsID < 0 {
		return 0, 0, fmt.Errorf("expected a cross-namespace veth, got %s type=%s index=%d peer=%d netnsid=%d",
			a.Name, dev.Type(), a.Index, a.ParentIndex, a.NetNsID)
	}
	return a.Index, a.ParentIndex, nil
}
