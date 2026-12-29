//go:build linux

// tcx-demo 在单个宿主机 veth 上挂载 TCX，通过交互命令管理策略。
package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/signal"
	"syscall"

	"netqos-cni/bpf"
	"netqos-cni/internal/dataplane"

	"github.com/cilium/ebpf"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: tcx-demo <host-veth>") // 运行时传入宿主机侧 veth 名称
		os.Exit(2)
	}
	// 收到 Ctrl+C 或 SIGTERM 后通知 run 退出，让它先完成清理。
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1])
	stop()
	if err != nil {
		fmt.Fprintf(os.Stderr, "%+v\n", err)
		os.Exit(1)
	}
	fmt.Println("TCX link and BPF objects closed")
}

func run(ctx context.Context, name string) (err error) {
	dev, err := net.InterfaceByName(name)
	if err != nil {
		return fmt.Errorf("lookup %q: %w", name, err)
	}

	// 加载程序和三个 Map，此时还没有网卡触发程序。
	var objs bpf.NetqosObjects
	// 获取 eBPF 内核对象句柄，赋值给 objs
	if err := bpf.LoadNetqosObjects(&objs, nil); err != nil {
		return fmt.Errorf("load netqos: %w", err)
	}
	defer func() { err = errors.Join(err, objs.Close()) }()
	maps, err := dataplane.NewMaps(&objs.NetqosMaps)
	if err != nil {
		return err
	}

	// 挂载ebpf程序
	lnk, err := dataplane.AttachIngress(dev.Index, objs.TcxNetqosEdt) // lnk：BPF Link 的句柄，TcxNetqosEdt：ebpf程序
	if err != nil {
		return fmt.Errorf("attach ingress on %s: %w", name, err)
	}
	// defer 后注册先执行，退出时先解除挂载，再关闭程序和 Map。
	defer func() { err = errors.Join(err, lnk.Close()) }()

	info, err := lnk.Info()
	if err != nil {
		return fmt.Errorf("read link info: %w", err)
	}
	fmt.Printf("TCX ingress dev=%s ifindex=%d link_id=%d prog_id=%d\n",
		name, dev.Index, info.ID, info.Program)

	// 打印map的配置信息
	// 用本次加载的 ID 区分同名 Map，方便另开终端核对。
	for _, m := range []*ebpf.Map{objs.QosCfgMap, objs.QosStateMap, objs.QosStatsMap} {
		meta, err := m.Info()
		if err != nil {
			return fmt.Errorf("read map info: %w", err)
		}
		id, ok := meta.ID()
		if !ok {
			return fmt.Errorf("%s ID unavailable", meta.Name)
		}
		fmt.Printf("%s id=%d\n", meta.Name, id)
	}
	return runCLI(ctx, os.Stdin, os.Stdout, maps, uint32(dev.Index))
}
