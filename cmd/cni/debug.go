package main

import (
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/containernetworking/cni/pkg/skel"
)

// 仅供 M2 联调。固定路径，避免从插件输入接收任意文件名。
var debugLogPath = "/run/netqos-cni-debug.jsonl"

// logRequest 只记录插件收到的输入。即使 debug 关闭，后面的 notify 仍会独立执行。
// 日志里出现 ADD 不能证明 Agent 已经收到请求或完成挂载。
func logRequest(command string, args *skel.CmdArgs) {
	// 单独读取诊断字段，DEL 不要求 prevResult，日志失败也不影响联网。
	var input struct {
		Debug      bool `json:"debug"`
		PrevResult *struct {
			Interfaces json.RawMessage `json:"interfaces"`
			IPs        json.RawMessage `json:"ips"`
		} `json:"prevResult"`
	}
	if json.Unmarshal(args.StdinData, &input) != nil || !input.Debug {
		return
	}

	pod := podArgs(args.Args)

	f, err := os.OpenFile(debugLogPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		fmt.Fprintln(os.Stderr, "netqos-cni debug:", err)
		return
	}
	defer f.Close()
	err = json.NewEncoder(f).Encode(map[string]any{
		"time": time.Now().UTC(), "command": command,
		"containerID": args.ContainerID, "ifName": args.IfName, "netns": args.Netns,
		"pod": pod, "prevResult": input.PrevResult,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "netqos-cni debug:", err)
	}
}
