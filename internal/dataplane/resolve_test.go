package dataplane

import (
	"net"
	"testing"

	"github.com/vishvananda/netlink"
)

// 重放漏挂时观察到的两个 MAC。序号是模拟值，NetNsID=0 也是有效值。
func TestCheckVeth(t *testing.T) {
	const name = "veth9350255c"
	dev := &netlink.Veth{LinkAttrs: netlink.LinkAttrs{
		Name: name, Index: 17, ParentIndex: 2, MasterIndex: 4, NetNsID: 0,
	}}
	bridge := &netlink.Bridge{LinkAttrs: netlink.LinkAttrs{Name: "cni0", Index: 4}}
	for _, mac := range []string{"b6:4e:ac:48:b1:5b", "b2:10:0a:5b:b8:34"} {
		dev.HardwareAddr, _ = net.ParseMAC(mac)
		if err := checkVeth(dev, bridge, name, 17, 2); err != nil {
			t.Fatalf("MAC %s: %v", mac, err)
		}
	}
	for label, change := range map[string]func(*netlink.Veth){
		"wrong name":   func(v *netlink.Veth) { v.Name = "vethOther" },
		"wrong host":   func(v *netlink.Veth) { v.Index++ },
		"wrong peer":   func(v *netlink.Veth) { v.ParentIndex++ },
		"no peer":      func(v *netlink.Veth) { v.ParentIndex = 0 },
		"same netns":   func(v *netlink.Veth) { v.NetNsID = -1 },
		"not enslaved": func(v *netlink.Veth) { v.MasterIndex = 0 },
		"wrong bridge": func(v *netlink.Veth) { v.MasterIndex++ },
	} {
		v := *dev
		change(&v)
		if err := checkVeth(&v, bridge, name, 17, 2); err == nil {
			t.Errorf("accepted %s", label)
		}
	}
	if checkVeth(&netlink.Dummy{LinkAttrs: dev.LinkAttrs}, bridge, name, 17, 2) == nil ||
		checkVeth(dev, &netlink.Dummy{LinkAttrs: bridge.LinkAttrs}, name, 17, 2) == nil {
		t.Fatal("accepted wrong device type")
	}
}
