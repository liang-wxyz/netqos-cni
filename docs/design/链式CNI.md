# 链式 CNI

每次调用一个进程。M2-A1 验证插件入口和网络结果透传，M2-B 起通过[本地通信](本地通信.md)通知 Agent。插件不持有挂载。

- [入口](../../cmd/cni/main.go) 使用官方 CNI skel 分发命令。从 CNI 0.3.0 起声明支持，模拟样本和用户在 master 上核对的 cbr0 配置均为 1.0.0。
- ADD 从标准输入读取插件配置，解析 `prevResult`，按配置版本输出标准 CNI Result。保留标准网络字段的语义，不保证 JSON 格式或自定义扩展字段不变。缺少或无法解析上游结果时返回 CNI 错误并非零退出。
- [ADD 信息提取](../../cmd/cni/notify.go)按 netns 和 IfName 匹配容器网卡，根据 IP 的接口下标选取 IPv4。当前 Flannel 环境中，取唯一无 sandbox 且名称以 veth 开头的宿主机候选。宿主机 MAC 可能在创建时变化，保留在上游结果中，不参与身份核验。
- [peer.Lookup](../../internal/dataplane/peer/lookup_linux.go) 用 `CNI_NETNS` 打开 Pod 网络命名空间，通过 `netlink.NewHandleAt` 创建路由查询句柄。查询 `eth0` 时取实际的 Index 和 ParentIndex。例如 `2: eth0@if17` 对应 Pod 序号 2 和宿主机序号 17。插件关闭句柄后只发送名称、序号及实例信息，Agent 不进入 Pod。查询失败或接口不唯一时跳过 QoS 通知并记录错误，保留有效的上游网络结果。
- DEL 由 skel 校验必要参数，允许没有 `CNI_NETNS` 和 `prevResult`。通知只依赖实例键和可选 Pod 信息，重复调用成功，stdout 为空。

## M2-A2 临时诊断

用户在 master 的 `flannel → portmap → bandwidth` 末尾追加了 `{"type":"netqos-cni","debug":true}`。此位置的 ADD 收到的是 bandwidth 返回的结果。见 [M2-A 实验记录](../里程碑/M2链式CNI验证.md)。

[日志](../../cmd/cni/debug.go) 默认关闭。开启后每次 ADD、DEL 各向 `/run/netqos-cni-debug.jsonl` 追加一行 JSON，创建权限为 0600。记录 UTC 时间、命令、ContainerID、IfName、NetNS、选定的 Kubernetes 身份字段和 prevResult 中的 interfaces、ips。DEL 缺少 prevResult 时记录 null。日志表示收到请求，不能证明执行成功。文件打开或写入失败只向 stderr 报错。

实验时用 `sudo tail -f /run/netqos-cni-debug.jsonl` 观察。日志包含节点上其他被调用实例的网络信息，无轮转，实验后去掉 debug 并清理日志。不要长期启用。

## 本地复测

在 Windows 仓库根目录、未设置交叉编译变量的 PowerShell 中执行。测试通过子进程模拟运行时调用，检查退出码和 stdout，不创建 Pod。

```powershell
go test -count=3 -v ./cmd/cni
```

要查看一次 ADD 的实际输出，可在独立的 PowerShell 窗口执行以下命令。[输入样本](../../cmd/cni/testdata/add.json) 中的接口、IP 和 netns 路径都是模拟值。

```powershell
$env:CNI_COMMAND = 'ADD'
$env:CNI_CONTAINERID = 'sandbox-A'
$env:CNI_IFNAME = 'eth0'
$env:CNI_NETNS = '/run/netns/test-pod'
$env:CNI_PATH = '/opt/cni/bin'
Get-Content -Raw cmd/cni/testdata/add.json | go run ./cmd/cni
```

预期 stdout 只输出样本里的 `prevResult` 内容。Windows 上直接运行会在 stderr 提示需要 Linux 查询 Pod 网卡。自动测试只在测试子进程中模拟网卡查询，通过临时 Unix Socket 验证收发。
