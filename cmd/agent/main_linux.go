// netqos-agent 常驻宿主机，接收本机链式 CNI 的网络事件，管理 TCX 挂载和带宽策略。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"math"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"netqos-cni/internal/dataplane"
	"netqos-cni/internal/ipc"
	"netqos-cni/internal/manager"
)

func main() {
	// flag 解析命令行参数
	// flag.Uint64 注册命令行参数 -rate-mbit，并返回*uint64，flag.Parse 解析启动参数后填入该值
	// 1 Mbit/s = 1,000,000 / 8 = 125,000 B/s，乘法前先拦截零值和溢出，写入日志。
	rate := flag.Uint64("rate-mbit", 100, "fixed egress limit per new attachment in Mbit/s")
	flag.Parse()
	// Ctrl+C 或 SIGTERM 会取消 ctx。Serve 据此停止接收连接，让 run 有机会清理资源。
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *rate == 0 || *rate > math.MaxUint64/125000 {
		log.Fatal("invalid -rate-mbit")
	}
	if err := run(ctx, *rate*125000); err != nil {
		log.Fatal(err)
	}
}

// run 按依赖顺序启动。命名返回值 err 让 defer 可以把清理错误合并回返回结果。
func run(ctx context.Context, rate uint64) (err error) {
	// 此处只创建 socket 的父目录，socket 文件由后面的 listen 创建。
	dir := filepath.Dir(ipc.SocketPath)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	// 打开目录取得文件描述符，权限检查通过后再调用 Flock 加锁。
	lock, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer lock.Close()

	// info 读取文件/目录的元数据
	info, err := lock.Stat()
	if err != nil {
		return err
	}
	// MkdirAll 遇到已有目录不会修改权限。0077 掩码检查组用户和其他用户的权限位。
	if info.Mode().Perm()&0077 != 0 || info.Sys().(*syscall.Stat_t).Uid != 0 {
		return fmt.Errorf("%s must be private and root-owned", dir)
	}
	// 独占锁已被另一实例持有时立即报错。run 返回时 lock.Close 会释放锁。
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("lock agent directory: %w", err)
	}

	// Node 加载一套共享的 BPF 对象的实例。Manager 保存每个接入的归属和 Link。
	// defer 后注册先执行，退出时先释放各个 Link，再关闭共享对象，最后释放目录锁。
	node, err := dataplane.NewNode()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, node.Close()) }()
	mgr := manager.New(node, rate)
	defer func() { err = errors.Join(err, mgr.Close()) }()

	// ln 监听状态的socket/监听器（还没开始 Accept）。启动到这里还没有为任何 Pod 写入策略。
	ln, err := listen(ipc.SocketPath)
	if err != nil {
		return err
	}
	log.Printf("listening on %s fixed_rate_Bps=%d", ipc.SocketPath, rate)
	// Serve 阻塞在接收循环中。下面的匿名函数由 serveConn 在请求校验通过后调用。
	// 所有连接共享同一个 mgr，回调的返回值决定发给 CNI 的成功或失败响应。
	return ipc.Serve(ctx, ln, func(req ipc.Request) error {
		e := mgr.Handle(req)
		log.Printf("command=%s pod=%s/%s uid=%s container=%s ifname=%s veth=%s host_ifindex=%d pod_ifindex=%d ip=%s error=%v",
			req.Command, req.PodNamespace, req.PodName, req.PodUID, req.ContainerID, req.IfName,
			req.HostVeth, req.HostIfIndex, req.PodIfIndex, req.PodIP, e)
		return e
	})
}

// listen 处理上次异常退出可能残留的 socket 文件。调用时已经持有目录锁。
// 先试连旧路径，明确拒绝连接才删除。遇到普通文件、活跃监听器或其他错误就退出。
func listen(path string) (net.Listener, error) {
	info, err := os.Lstat(path)
	if err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("%s is not a socket", path)
		}
		// 试连旧 socket，若被拒绝就删除。若连上了，说明已有 Agent 正在监听。
		conn, err := net.DialTimeout("unix", path, ipc.Timeout)
		if err == nil {
			conn.Close()
			return nil, errors.New("agent already listening")
		}
		if !errors.Is(err, syscall.ECONNREFUSED) {
			return nil, err
		}
		if err = os.Remove(path); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	// 正常退出由 Serve 关闭监听器，Go 会移除本次 Listen 创建的 socket 文件。
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err = os.Chmod(path, 0600); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}
