// Package manager 串行协调单节点的网络事件与数据面变更。
package manager

import (
	"errors"
	"fmt"
	"log"
	"sync"

	"netqos-cni/internal/ipc"
	"netqos-cni/internal/state"
)

// Backend 是 Manager 使用的数据面操作接口。Linux 下由 *dataplane.Node 实现。
type Backend interface {
	Resolve(name string, hostIndex, podIndex int) error // 核对宿主机 veth 与 Pod 端的配对。
	Attach(index int) (state.Link, error)               // 挂载已有程序，返回由 Manager 持有的 Link。
	Apply(index int, rate uint64) error                 // 按 ifindex 写入配置并读回，速率单位 B/s。
	Clear(index int) error                              // 删除该 ifindex 的配置、时间表和统计。
}

// Manager 用同一把锁保护 Table 中的归属记录和对应的数据面操作。
type Manager struct {
	mu      sync.Mutex
	table   *state.Table
	backend Backend
	rate    uint64 // M2 对每个受管接口分别应用这一固定速率，单位 B/s。
}

// New 从空表启动。只有后续收到的 ADD 才会触发挂载，已有 Pod 不会自动补管。
func New(backend Backend, rate uint64) *Manager {
	return &Manager{table: state.New(), backend: backend, rate: rate}
}

// Handle 校验请求，串行处理各个连接发来的 ADD 和 DEL。
func (m *Manager) Handle(req ipc.Request) error {
	// 校验请求，加锁
	if err := req.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	// 判断命令类型
	switch req.Command {
	case ipc.CommandAdd:
		return m.add(req)
	case ipc.CommandDel:
		return m.del(req)
	default:
		return fmt.Errorf("unsupported command %q", req.Command)
	}
}

// add 为新接入的 veth 挂载程序并写入限速策略。
func (m *Manager) add(req ipc.Request) error {
	// 先按实例键查找，重复 ADD 返回错误。
	key := state.Key{ContainerID: req.ContainerID, IfName: req.IfName}
	if m.table.Get(key) != nil {
		return errors.New("attachment already exists")
	}

	// CNI 从 Pod 端读取对端序号。先从宿主机反向核验，再用这个序号查表。
	index := req.HostIfIndex
	if err := m.backend.Resolve(req.HostVeth, index, req.PodIfIndex); err != nil {
		return err
	}

	// 可能的情况：A pod被删除，但 Agent没收到 DEL，B创建时复用了 A的 ifindex，要先删除A的旧纪录
	if old := m.table.Owner(index); old != nil {
		// 只有旧 Link 已脱离设备，或上次只剩 Map 未清完，才允许回收旧记录。
		// 名称或 MAC 变化都不能证明旧网卡已被删除。
		if old.Link != nil {
			attached, err := old.Link.IfIndex()
			if err != nil {
				return fmt.Errorf("check previous link at ifindex %d: %w", index, err)
			}
			if attached != 0 {
				return errors.New("veth belongs to another attachment")
			}
		}
		if err := m.release(old); err != nil {
			return err
		}
	}

	link, err := m.backend.Attach(index)
	if err != nil {
		return err
	}

	// 先记下 Link 和 ifindex，写策略失败时也能用 release 清理。
	b := &state.Binding{
		Key: key, PodUID: req.PodUID,
		HostVeth: req.HostVeth,
		Index:    index, Link: link,
	}
	if !m.table.Insert(b) {
		return errors.Join(errors.New("attachment conflict"), link.Close())
	}

	// 挂载期间网卡可能被删除或替换，写策略前再核验一次。
	if err := m.backend.Resolve(b.HostVeth, index, req.PodIfIndex); err != nil {
		return errors.Join(errors.New("veth changed during attach"), err, m.release(b))
	}

	// 最后写入限速策略
	if err := m.backend.Apply(index, m.rate); err != nil {
		return errors.Join(err, m.release(b))
	}
	return nil
}

// del 按实例键查找接入记录。重复 DEL 找不到记录时也算成功。
func (m *Manager) del(req ipc.Request) error {
	key := state.Key{ContainerID: req.ContainerID, IfName: req.IfName}
	b := m.table.Get(key)
	if b == nil {
		return nil
	}
	// 请求和记录都有 Pod UID 时，两者不一致就拒绝删除。
	if req.PodUID != "" && b.PodUID != "" && req.PodUID != b.PodUID {
		return errors.New("pod UID conflicts with recorded attachment")
	}
	return m.release(b)
}

// release 解除挂载、清理三张 Map，全部成功后才删除接入记录。
func (m *Manager) release(b *state.Binding) error {
	// 两个索引必须仍然指向同一个 Binding 对象，防止旧记录删除新实例的 Map 项。
	if m.table.Get(b.Key) != b || m.table.Owner(b.Index) != b {
		return errors.New("stale interface owner")
	}
	if b.Link != nil {
		if err := b.Link.Close(); err != nil {
			return fmt.Errorf("detach ifindex %d: %w", b.Index, err)
		}
		b.Link = nil // 如果后面的 Clear 失败，下次只重试清表。
	}
	if err := m.backend.Clear(b.Index); err != nil {
		return fmt.Errorf("clear ifindex %d: %w", b.Index, err)
	}
	m.table.Remove(b)
	log.Printf("released container=%s veth=%s ifindex=%d", b.Key.ContainerID, b.HostVeth, b.Index)
	return nil
}

// Close 在 IPC 等待所有请求结束后调用。逐一释放 Link，汇总错误后交给 run，
// 最后由 run 调用 Node.Close 关闭共享程序和 Map。
func (m *Manager) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	var err error
	for _, b := range m.table.All() {
		err = errors.Join(err, m.release(b))
	}
	return err
}
