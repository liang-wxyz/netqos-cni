# M2-A 链式 CNI 验证

用户在 Windows 运行 `go test -count=3 -v ./cmd/cni`，A1 的透传、异常输入、重复 DEL 三项测试均通过。以下 A2 实验由用户在 master-node 手动执行，Codex 根据用户提供的输出整理。时间按插件日志计，均为 2026-12-30 UTC。

## 实验条件

- 仅 master 安装 `/var/lib/rancher/k3s/data/cni/netqos-cni`。网络 cbr0，CNI 1.0.0，插件顺序为 `flannel → portmap → bandwidth → netqos-cni`。
- 配置文件为 `/var/lib/rancher/k3s/agent/etc/cni/net.d/10-flannel.conflist`。用户修改前核对过 `~/netqos-cni/10-flannel.conflist.bak` 与原文件一致。
- 测试 Pod 为 `default/qos-test`。调试配置和日志格式见[链式 CNI](../design/链式CNI.md)。实验结束时尚未确认关闭 debug。

## 观察

| 字段 | ADD 06:57:05 | 最后一条 DEL 07:24:28 |
|---|---|---|
| ContainerID | `f797aac4…07766`（缩写） | 完整值与 ADD 一致 |
| IfName | eth0 | eth0 |
| Pod UID | `2e0bda44-3483-443a-9dba-95ff20758198` | 与 ADD 一致 |
| NetNS | `/var/run/netns/cni-45937196-4772-182f-6d0e-c29dcc166efb` | 空字符串 |
| prevResult | cni0、veth6cfeb992、eth0，IP 为 10.42.0.9/24 | 日志显示 null |

用户确认 Pod Running，跨节点 ping 正常。删除前用 `ip -d link show dev veth6cfeb992` 和 `sudo kubectl exec qos-test -- ip link show eth0` 观察到宿主机 `8: veth6cfeb992@if2`、Pod 内 `2: eth0@if8`，两端 MAC 均与 ADD 一致。IP 条目的 `interface: 2` 指向接口数组下标，不能当作内核 ifindex。

删除后宿主机已查不到该 veth。仅查看了最后一条 DEL，无法判断调用次数或 veth 消失的时刻。当前插件没有挂载 TCX 或写 Map，尚未验证 QoS 资源回收。

## 对后续设计的约束

DEL 需要能在缺少 NetNS、prevResult 和可选 Pod 信息时定位 ADD 留下的记录。当前单网络下可用 ContainerID 和 IfName 关联请求。清理前仍需核验资源归属。ADD 中的宿主机接口名和 MAC 可用于核验候选接口，不能假定所有上游结果的接口顺序与样本一致。
