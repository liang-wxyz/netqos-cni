// netqos-cni 接在主插件之后，保留上游的网络配置。
package main

import (
	"encoding/json"

	"netqos-cni/internal/ipc"

	"github.com/containernetworking/cni/pkg/skel"
	"github.com/containernetworking/cni/pkg/types"
	"github.com/containernetworking/cni/pkg/version"
)

func main() {
	// skel 读取环境变量和 stdin，分发 ADD/DEL，统一处理 VERSION 和 CNI 错误输出。
	skel.PluginMainFuncs(skel.CNIFuncs{
		Add: cmdAdd,
		Del: cmdDel,
	}, version.VersionsStartingFrom("0.3.0"), "netqos-cni")
}

func cmdAdd(args *skel.CmdArgs) error {
	logRequest("ADD", args)
	var conf types.PluginConf
	if err := json.Unmarshal(args.StdinData, &conf); err != nil {
		return types.NewError(types.ErrDecodingFailure, "invalid network config", err.Error())
	}
	if len(conf.RawPrevResult) == 0 {
		return types.NewError(types.ErrInvalidNetworkConfig, "netqos-cni requires prevResult", "")
	}
	if err := version.ParsePrevResult(&conf); err != nil {
		return types.NewError(types.ErrInvalidNetworkConfig, "invalid prevResult", err.Error())
	}

	// 上游结果缺失或无法解析时，前面已返回 CNI 错误。拿到有效结果后，
	// 即使 QoS 通知失败也照常透传，stdout 只输出给运行时的网络结果。
	notify(args, ipc.CommandAdd, conf.PrevResult)
	return types.PrintResult(conf.PrevResult, conf.CNIVersion)
}

func cmdDel(args *skel.CmdArgs) error {
	logRequest("DEL", args)
	// DEL 时 netns 和 prevResult 都可能缺失。Agent 用 ADD 时保存的实例记录定位资源。
	notify(args, ipc.CommandDel, nil)
	return nil
}
