package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"netqos-cni/internal/dataplane/peer"
	"netqos-cni/internal/ipc"

	"github.com/containernetworking/cni/pkg/skel"
	"github.com/containernetworking/cni/pkg/types"
	current "github.com/containernetworking/cni/pkg/types/100"
)

var socketPath = ipc.SocketPath
var lookupPeer = peer.Lookup

// notify 负责从本次 CNI 调用组装请求，实际建连和收发由 ipc.Notify 完成。
// 提取接口或通信失败只写 stderr，不打断主插件联网。
func notify(args *skel.CmdArgs, command string, prev types.Result) {
	pod := podArgs(args.Args)
	req := ipc.Request{Command: command, ContainerID: args.ContainerID, IfName: args.IfName,
		PodUID: pod["K8S_POD_UID"], PodName: pod["K8S_POD_NAME"], PodNamespace: pod["K8S_POD_NAMESPACE"]}
	var err error
	if command == ipc.CommandAdd {
		err = addNetwork(&req, args.Netns, prev)
	}
	if err == nil {
		err = ipc.Notify(socketPath, req, ipc.Timeout)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "netqos-cni %s %s/%s: %v\n", command, req.ContainerID, req.IfName, err)
	}
}

// podArgs 从分号分隔的 CNI_ARGS 中挑出身份字段，供调试日志和通知消息共用。
func podArgs(raw string) map[string]string {
	pod := make(map[string]string)
	for field := range strings.SplitSeq(raw, ";") {
		key, value, ok := strings.Cut(field, "=")
		if !ok {
			continue
		}
		switch key {
		case "K8S_POD_NAMESPACE", "K8S_POD_NAME", "K8S_POD_UID", "K8S_POD_INFRA_CONTAINER_ID":
			pod[key] = value
		}
	}
	return pod
}

// 当前仅支持实测的 Flannel 默认网络。候选不唯一时不猜测数组下标。
func addNetwork(req *ipc.Request, netns string, prev types.Result) error {
	result, err := current.NewResultFromResult(prev)
	if err != nil {
		return err
	}
	// podIndex 是 prevResult.interfaces 的数组下标，供下面关联 IP 使用。
	// 即使它碰巧和 Pod 内 eth0 的 ifindex 相同，二者也没有固定关系。
	podIndex := -1
	for i, dev := range result.Interfaces {
		if dev == nil {
			continue
		}
		// Pod 侧用 netns 路径和网卡名一起匹配，例如 /var/run/netns/... 中的 eth0。
		if dev.Sandbox != "" && dev.Sandbox == netns && dev.Name == req.IfName {
			if podIndex != -1 {
				return errors.New("ambiguous sandbox interface")
			}
			podIndex = i
		}
		// 宿主机侧的 cni0 和 veth 都可能没有 Sandbox，先按实测的名称前缀选候选。
		// 宿主机 MAC 可能已经被 udev 改写，只取名称，不把 MAC 当作身份证明。
		if dev.Sandbox == "" && strings.HasPrefix(dev.Name, "veth") {
			if req.HostVeth != "" {
				return errors.New("ambiguous host veth")
			}
			req.HostVeth = dev.Name
		}
	}
	if podIndex < 0 || req.HostVeth == "" {
		return errors.New("missing sandbox interface or host veth")
	}
	// ADD 时 Pod netns 仍可用。由短命的 CNI 进程查询，Agent 不需要进入 Pod。
	req.PodIfIndex, req.HostIfIndex, err = lookupPeer(netns, req.IfName)
	if err != nil {
		return fmt.Errorf("resolve Pod veth %s: %w", req.IfName, err)
	}
	// 只取该 Pod 网卡关联的第一个 IPv4，去掉 /24 等前缀长度。缺失时允许留空。
	for _, ip := range result.IPs {
		if ip != nil && ip.Interface != nil && *ip.Interface == podIndex && ip.Address.IP.To4() != nil {
			req.PodIP = ip.Address.IP.String()
			break
		}
	}
	return nil
}
