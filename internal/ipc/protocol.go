// Package ipc 定义链式 CNI 和节点 Agent 共享的本地通信协议。
package ipc

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
)

const (
	CommandAdd = "ADD"
	CommandDel = "DEL"
)

// Request 表示一次网络事件。当前单网络下，ContainerID 和 IfName 共同标识一次网络接入。
type Request struct {
	Command     string `json:"command"`
	ContainerID string `json:"containerID"`
	IfName      string `json:"ifName"`

	PodUID       string `json:"podUID,omitempty"`
	PodName      string `json:"podName,omitempty"`
	PodNamespace string `json:"podNamespace,omitempty"`
	PodIP        string `json:"podIP,omitempty"` // IPv4 地址，不带前缀长度。

	// ADD 必填，DEL 省略。名称来自 prevResult，两个序号来自 Pod 内的 veth。
	// 例如 2: eth0@if17 对应 PodIfIndex=2、HostIfIndex=17。
	HostVeth    string `json:"hostVeth,omitempty"`
	HostIfIndex int    `json:"hostIfIndex,omitempty"`
	PodIfIndex  int    `json:"podIfIndex,omitempty"`
}

// Validate 合法性校验，只检查消息字段，不查询宿主机，也不判断资源归属。
func (r Request) Validate() error {
	if strings.TrimSpace(r.ContainerID) == "" || strings.TrimSpace(r.IfName) == "" {
		return errors.New("containerID and ifName are required")
	}
	switch r.Command {
	case CommandDel:
		// DEL 时接口可能已经消失，不依赖 ADD 的网络字段。
		return nil
	case CommandAdd:
		if strings.TrimSpace(r.HostVeth) == "" {
			return errors.New("ADD requires hostVeth")
		}
		if r.HostIfIndex <= 0 || r.PodIfIndex <= 0 {
			return errors.New("ADD requires positive hostIfIndex and podIfIndex")
		}
		if r.PodIP != "" {
			if ip, err := netip.ParseAddr(r.PodIP); err != nil || !ip.Is4() {
				return errors.New("podIP must be an IPv4 address without a prefix")
			}
		}
		return nil
	default:
		return fmt.Errorf("unsupported command %q", r.Command)
	}
}

// Response 表示 Agent 的处理结果。通信超时等本地错误由调用方单独处理。
type Response struct {
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`
}

// Validate 合法性校验，检查响应是否完整。带明确原因的失败响应也是合法消息。
func (r Response) Validate() error {
	if r.Success && r.Error != "" {
		return errors.New("successful response must not contain an error")
	}
	if !r.Success && strings.TrimSpace(r.Error) == "" {
		return errors.New("failed response requires an error")
	}
	return nil
}
