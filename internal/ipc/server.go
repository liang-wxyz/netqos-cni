package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"sync"
	"syscall"
	"time"
)

// Serve 接管监听器。每个连接单独收发，handle 负责对共享状态加锁。
// 退出时先停止接收，再等在途回调结束，最后由调用方释放数据面。
func Serve(ctx context.Context, ln net.Listener, handle func(Request) error) error {
	// wg 并发计数栅栏，用来追踪当前还在跑的连接/回调 goroutine 数量
	var wg sync.WaitGroup
	defer wg.Wait()
	defer ln.Close()
	// Accept 可能正阻塞着等下一个连接。取消 ctx 时主动关闭监听器，唤醒 Accept。
	// 若 Serve 因其他错误先返回，stop 会取消尚未执行的回调。
	stop := context.AfterFunc(ctx, func() { ln.Close() })
	defer stop()
	// 每个在处理的连接占一个名额。名额耗尽就关闭新连接，避免无限创建 goroutine。
	slots := make(chan struct{}, 64)
	var retryDelay time.Duration
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			// Serve 返回会触发整个 Agent 清理。文件描述符或内核缓冲暂时不足时，
			// 保留现有挂载并退避重试。监听器损坏等其他错误仍交给 run 处理。
			if !acceptResourceError(err) {
				return err
			}
			retryDelay = min(time.Second, max(10*time.Millisecond, retryDelay*2))
			log.Printf("ipc: accept: %v, retrying in %s", err, retryDelay)
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(retryDelay):
				continue
			}
		}
		retryDelay = 0
		select {
		case slots <- struct{}{}:
			// wg.Go 同时启动并跟踪协程。退出时释放本连接和名额，监听器继续服务其他 Pod。
			wg.Go(func() {
				defer func() { <-slots }()
				defer conn.Close()
				if err := serveConn(conn, handle); err != nil {
					log.Printf("ipc: %v", err)
				}
			})
		default:
			conn.Close()
			log.Print("ipc: too many connections")
		}
	}
}

func acceptResourceError(err error) bool {
	return errors.Is(err, syscall.EMFILE) || errors.Is(err, syscall.ENFILE) ||
		errors.Is(err, syscall.ENOBUFS) || errors.Is(err, syscall.ENOMEM)
}

// serveConn 处理一条连接上的一次请求。handle 是 Agent 注册的回调，内部调用 mgr.Handle。
// 连接的 deadline 只约束读写，无法中断已经开始的内核操作。
func serveConn(conn net.Conn, handle func(Request) error) error {
	if err := conn.SetDeadline(time.Now().Add(Timeout)); err != nil {
		return err
	}
	var req Request
	err := json.NewDecoder(io.LimitReader(conn, maxMessage)).Decode(&req)
	// 即使客户端校验过，服务端仍要独立校验。解码或校验失败时跳过业务回调。
	if err == nil {
		err = req.Validate()
	}
	if err == nil {
		err = handle(req)
	}
	// 处理错误写入响应给客户端。函数返回值只报告连接设置或发送响应时的错误。
	resp := Response{Success: err == nil}
	if err != nil {
		resp.Error = err.Error()
	}
	return json.NewEncoder(conn).Encode(resp)
}
