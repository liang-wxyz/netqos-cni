package dataplane

import (
	"fmt"

	"github.com/cilium/ebpf"
	"github.com/cilium/ebpf/link"
)

// AttachIngress 将已加载的程序挂到宿主机网卡的 TCX ingress。
// 调用方负责保留返回的 Link，并在卸载时关闭它。
func AttachIngress(ifindex int, prog *ebpf.Program) (link.Link, error) {
	if ifindex <= 0 || prog == nil {
		return nil, fmt.Errorf("TCX ingress requires a positive ifindex and a program")
	}
	return link.AttachTCX(link.TCXOptions{
		Interface: ifindex,
		Program:   prog,
		Attach:    ebpf.AttachTCXIngress,
	})
}
