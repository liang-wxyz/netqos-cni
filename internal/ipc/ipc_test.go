package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"sync"
	"syscall"
	"testing"
	"time"
)

// 第一次模拟进程文件描述符用尽，之后恢复正常监听。
type exhaustedOnce struct {
	net.Listener
	failed bool
}

func (l *exhaustedOnce) Accept() (net.Conn, error) {
	if !l.failed {
		l.failed = true
		return nil, &net.OpError{Op: "accept", Net: "unix", Err: syscall.EMFILE}
	}
	return l.Listener.Accept()
}

func TestAcceptRetriesResourceError(t *testing.T) {
	t.Chdir(t.TempDir())
	ln, err := net.Listen("unix", "retry.sock")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, &exhaustedOnce{Listener: ln}, func(Request) error { return nil })
	}()
	req := Request{Command: CommandDel, ContainerID: "A", IfName: "eth0"}
	if err := Notify("retry.sock", req, Timeout); err != nil {
		t.Fatal(err)
	}
	// 未取消 ctx 就关闭监听器属于不可恢复的错误，不能一直重试。
	ln.Close()
	if err := <-done; !errors.Is(err, net.ErrClosed) {
		t.Fatalf("expected listener error, got %v", err)
	}
}

// TestServe 同时运行服务端和多个客户端，用测试回调代替 Manager。
// 覆盖并发收发、回调返回错误，以及绕过客户端校验直接传入空请求的情况。
func TestServe(t *testing.T) {
	t.Chdir(t.TempDir()) // 沙箱的临时目录绝对路径可能超过 UDS 上限。
	path := "a.sock"
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, ln, func(req Request) error {
			if req.ContainerID == "reject" {
				return errors.New("rejected")
			}
			return nil
		})
	}()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	// 一个连接不发数据时，其他 Pod 仍应得到响应。
	idle, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer idle.Close()
	req := Request{Command: CommandDel, ContainerID: "A", IfName: "eth0"}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if err := Notify(path, req, Timeout); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	req.ContainerID = "reject"
	if err := Notify(path, req, Timeout); err == nil || err.Error() != "agent: rejected" {
		t.Fatalf("unexpected error %v", err)
	}
	if err := json.NewEncoder(idle).Encode(Request{}); err != nil {
		t.Fatal(err)
	}
	var resp Response
	if err := json.NewDecoder(idle).Decode(&resp); err != nil || resp.Success || resp.Error == "" {
		t.Fatalf("invalid request: %+v %v", resp, err)
	}
}

func TestClientTimeout(t *testing.T) {
	t.Chdir(t.TempDir())
	path := "t.sock"
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	// 接收请求但不给响应。
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(time.Second))
		var req Request
		json.NewDecoder(conn).Decode(&req)
		var buf [1]byte
		conn.Read(buf[:])
	}()
	err = Notify(path, Request{Command: CommandDel, ContainerID: "a", IfName: "eth0"}, 100*time.Millisecond)
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("want deadline exceeded, got %v", err)
	}
	<-done
}
