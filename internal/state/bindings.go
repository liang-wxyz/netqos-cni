// Package state 保存本节点当前网络接入和宿主机接口的双向映射。
// 调用方必须串行修改映射和对应的内核资源。
package state

import "io"

// Key 标识当前单网络下的一次接入。IfName 是 Pod 内的网卡名，例如 eth0。
type Key struct {
	ContainerID string
	IfName      string
}

// Link 只暴露 Manager 需要的两个操作。网卡消失后，旧 Link 的 FD 仍可能开着，
// 此时内核报告的挂载 ifindex 为 0，可以区分索引复用和抢占活跃网卡。
type Link interface {
	io.Closer
	IfIndex() (int, error)
}

// Binding 把一次网络接入关联到宿主机设备和本进程持有的 TCX Link。
// 即使 CNI 在 DEL 时拿不到 prevResult，Manager 也能用 Key 找回这些信息。
type Binding struct {
	Key      Key
	PodUID   string
	HostVeth string
	Index    int  // 宿主机 veth 的 ifindex，也是三张内核 Map 使用的键。
	Link     Link // 已关闭但尚未清完 Map 时为 nil。
}

// Table 存储在 Agent 进程内存中，agent 的管理总表。一次只能有一个协程访问 Table
// 两个 map 哈希表，value一样，key不同。一个是cni给的记录，一个是host veth的ifindex
// 例如 byKey[{A, eth0}] 和 byIndex[8] 都指向 A 的记录
type Table struct {
	byKey   map[Key]*Binding
	byIndex map[int]*Binding
}

func New() *Table {
	return &Table{byKey: make(map[Key]*Binding), byIndex: make(map[int]*Binding)}
}

// Get 按 CNI 提供的实例键查找，供重复 ADD 和 DEL 使用。
func (t *Table) Get(k Key) *Binding { return t.byKey[k] }

// Owner 反查谁占用这个 ifindex，写入或删除策略前需要核对。
func (t *Table) Owner(index int) *Binding { return t.byIndex[index] }

// All 复制当前记录的指针列表，Manager 退出时可以逐条释放并删除记录。
func (t *Table) All() []*Binding {
	out := make([]*Binding, 0, len(t.byKey))
	for _, b := range t.byKey {
		out = append(out, b)
	}
	return out
}

// Insert 两个哈希表同时插入，调用前必须保证没有重复键
func (t *Table) Insert(b *Binding) bool {
	if t.byKey[b.Key] != nil || t.byIndex[b.Index] != nil {
		return false
	}
	t.byKey[b.Key], t.byIndex[b.Index] = b, b
	return true
}

// Remove 只移除两个索引。调用前由 Manager 关闭 Link 并清理内核 Map。
func (t *Table) Remove(b *Binding) {
	if t.byKey[b.Key] == b && t.byIndex[b.Index] == b {
		delete(t.byKey, b.Key)
		delete(t.byIndex, b.Index)
	}
}
