# M2 节点 Agent 交接

**M2 专项开发和主流程回归已完成，建议进入 M3 注解热更新。** 阶段验收由总控对照[第一版需求](../第一版需求.md)确认。实验细节见[链式 CNI 验证](M2链式CNI验证.md)和[节点联调](M2节点联调.md)。

## 可复制给总控的摘要

> M2 保留 k3s Flannel，链末 CNI 通过本机 Unix Socket 通知 Agent。CNI 读取 Pod 端 veth 两个序号，Agent 在宿主机反向核验，避免依赖可能变化的 MAC。Manager 按网络接入和 ifindex 双向查表，持有每个接口的 TCX Link，自动配置固定带宽，DEL 只回收本实例资源。
>
> 用户在双节点 Flannel VXLAN、ens33 使用 fq 的环境下实测。修复前，跨节点 IPv4 TCP 单流、每次新建连接、iperf3 运行 20 秒，接收端基线 1.11 Gbit/s，100 Mbit/s 策略下为 99.5 Mbit/s，另一轮重放两次旧 DEL 后为 99.4 Mbit/s。另验证删除清理、Agent 正常退出及停机时新 Pod 联网。配对修复后，用户验证了真实 ADD、TCX 挂载、配置读回和 DEL 清理，未重测吞吐。
>
> Codex 已跑全仓单测、Manager 和 IPC 竞态检测、Linux/amd64 交叉编译和 go vet，并在 master 只读核验 4 张 veth。真实 ifindex 复用仍只有模拟覆盖。M3 需将 Pod UID 对应的注解与存活的接入记录协调，覆盖两种事件顺序及双 Pod 隔离。Agent 重启补管和 DaemonSet 留给 M4。详见 docs/里程碑/M2节点Agent交接.md。

## 当前接口与约束

| 入口 | 现状及接手时要注意的地方 |
|---|---|
| [链式 CNI](../design/链式CNI.md) | master 上验证的 ADD 顺序为 `flannel → portmap → bandwidth → netqos-cni`，DEL 反向执行。CNI 只在 ADD 查询 Pod netns。Agent 不进入 Pod。主插件负责 veth、IP 和基础联网 |
| [本地通信](../design/本地通信.md) | `/run/netqos/agent.sock` 上一连接一请求。ADD 提供 `hostVeth`、`hostIfIndex`、`podIfIndex`，旧版 `hostMAC` 协议不兼容。客户端建连和读写共用 1 秒。有效网络结果在 QoS 通知失败时仍通过 stdout 交还运行时。超时不能证明 Agent 未执行 |
| [Manager](../../internal/manager/manager.go) 和 [Table](../../internal/state/bindings.go) | `Get(key)` 按接入查记录，key 由 ContainerID 和 IfName 组成。`Owner(ifindex)` 查当前归属。重复 ADD 返回错误并保留现状，DEL 查不到记录就成功。Pod UID 可缺失，双方都有值时 DEL 必须匹配。连接并发收发，资源变更在同一把锁内串行执行，无先到先处理保证 |
| [数据面](../design/数据面管理.md) | `manager.New(node, rate)` 当前对每个新接入使用固定速率。`Node.Apply(index, rate)` 按 B/s 写入并读回。DEL 关闭自有 Link、清三张 Map、移除 Binding。清理失败保留记录，后续 DEL 可继续处理。没有后台重试或重启补管 |

本轮安装与验证在 master-node 上进行，配套构建位于 `~/netqos-cni/m2-peer/`。下次实验前实查 Agent 进程、插件链、debug 开关、队列和 Pod，不沿用旧的内核对象 ID。若 Agent 仍以固定带宽运行，新接入会自动套用该额度。

## M3 要先分开的两个动作

| 事件 | 预期行为 |
|---|---|
| 运行中删除带宽注解 | Pod 继续联网。清配置与时间表，保留接入关系，使重新添加注解不依赖下一次 CNI ADD。[Maps.DeleteConfig](../../internal/dataplane/map.go) 已能清这两项并保留统计，当前 Node 和 Manager.Backend 尚未暴露这个操作 |
| CNI DEL | 校验归属后释放接入资源。沿用 `Manager.release` 和 `Node.Clear`，清理范围包含统计和内存记录 |

建议先用 Pod UID 对齐策略事件和网络事件。必须区分“还没有收到 Pod 信息”“已确认无注解”“注解值非法”。同名重建、缺 UID、旧事件迟到、清理未完成时，不能只凭 Pod 名或 ifindex 改写策略。是否为无策略的 Pod 保留 Link、如何处理缺 UID 以及如何替换固定速率入口，留给 M3 讨论。其余边界见[待验证风险](../待验证风险.md)。

## 可复制到 M3 专项对话的 prompt

```text
这是 netqos-cni 的 M3 专项开发对话。请用中文，严格按 AGENTS.md 协作，不执行 git add、commit 或 push。

先读 AGENTS.md、docs/第一版需求.md、docs/里程碑/M2节点Agent交接.md、docs/design/数据面管理.md、docs/design/本地通信.md。核对 cmd/agent、internal/manager、internal/state、internal/ipc、internal/dataplane 中现有接口和相关测试。需要实验依据时看 docs/里程碑/M2节点联调.md。

目标是让节点 Agent 用 client-go 的 Pod Informer 监听本节点普通 Pod 的 net-qos.io/egress-bandwidth，运行中更新默认网卡出方向带宽，不重建 Pod、不重连 TCP。保留 Flannel 和现有 CNI 配对流程。client-go 放在 internal/k8s，CNI 不访问 Kubernetes API。

结合一个 Pod 讲清先有注解和先有 CNI ADD 两种顺序如何最终生效。用 Pod UID 关联实例，考虑同名重建、缺 UID 和旧事件。无注解或删除注解时不限速，清配置和时间状态。首次非法值放行并报错，已有策略改成非法值时保留上一条有效策略并报错。覆盖重新添加及两个 Pod 分别 10M、100M 的隔离。记录策略写入与吞吐稳定的时间，区分实测和推断。DaemonSet、重启补管归 M4，延迟注解、入向限速、CRD 暂不做。

我希望快速推进，每次一个可验证的小功能。陌生技术先用操作对象、关键 API 和小例子讲清，重要选型和跨模块改动先说明取舍，给我参与机会。不要把整个模块一次生成。

第一轮先给简短的数据流和开发顺序，然后只实现 M3-A 注解解析及表驱动测试。建议放在 internal/k8s，先不引入 client-go。区分缺失、有效、非法，正整数加大写 M 按十进制换算，100M 等于 12,500,000 B/s，检查溢出。先跑 go test -count=1 ./internal/k8s，说明改动、测试结果以及下一步需要我决定的事项。
```
