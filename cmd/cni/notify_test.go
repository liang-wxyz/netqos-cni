package main

import (
	"context"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"netqos-cni/internal/ipc"
)

func startTestAgent(t *testing.T, handle func(ipc.Request) error) {
	t.Helper()
	t.Chdir(t.TempDir())
	path := "c.sock"
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	old := testSocket
	testSocket = path
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- ipc.Serve(ctx, ln, handle) }()
	t.Cleanup(func() {
		testSocket = old
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
}

// TestNotifyAgent 让 CNI 子进程通过真实的临时 socket 发 ADD 和 DEL。
// 测试回调只收集消息，验证字段提取和传输，不需要 Linux 网卡或 BPF 权限。
func TestNotifyAgent(t *testing.T) {
	input, err := os.ReadFile("testdata/add.json")
	if err != nil {
		t.Fatal(err)
	}
	requests := make(chan ipc.Request, 3)
	startTestAgent(t, func(r ipc.Request) error { requests <- r; return nil })
	// 两个 MAC 来自同一次失败的 ADD。上游结果应原样透传，两次通知的配对相同。
	for _, mac := range []string{"b6:4e:ac:48:b1:5b", "b2:10:0a:5b:b8:34"} {
		add := strings.Replace(string(input), "02:00:00:00:00:01", mac, 1)
		checkAddResult(t, []byte(add), invoke(t, "ADD", add, 0))
	}
	invoke(t, "DEL", configOnly, 0)
	add := ipc.Request{Command: "ADD", ContainerID: "sandbox-A", IfName: "eth0", PodUID: "uid-A",
		PodNamespace: "default", PodName: "demo", HostVeth: "veth123", HostIfIndex: 17, PodIfIndex: 7, PodIP: "10.42.0.20"}
	for _, want := range []ipc.Request{
		add, add,
		{Command: "DEL", ContainerID: "sandbox-A", IfName: "eth0"},
	} {
		select {
		case got := <-requests:
			if got != want {
				t.Fatalf("got %+v want %+v", got, want)
			}
		case <-time.After(time.Second):
			t.Fatalf("missing %s", want.Command)
		}
	}
}

func TestMissingPeerPreservesResult(t *testing.T) {
	input, err := os.ReadFile("testdata/add.json")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("NETQOS_TEST_NO_PEER", "1")
	requests := make(chan ipc.Request, 2)
	startTestAgent(t, func(r ipc.Request) error { requests <- r; return nil })
	checkAddResult(t, input, invoke(t, "ADD", string(input), 0))
	invoke(t, "DEL", configOnly, 0)
	select {
	case got := <-requests:
		if got.Command != ipc.CommandDel {
			t.Fatalf("unexpected request with no peer: %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("DEL must not require peer lookup")
	}
}

// 模拟 Agent 收到 ADD 后迟迟未回包。直到 CNI 子进程退出才允许回调返回。
// 预期客户端等满期限后仍以 0 退出，stdout 保留完整的上游结果。
func TestAddPreservesResultOnAgentTimeout(t *testing.T) {
	input, err := os.ReadFile("testdata/add.json")
	if err != nil {
		t.Fatal(err)
	}
	handled := make(chan struct{}, 1)
	release := make(chan struct{})
	defer close(release)
	startTestAgent(t, func(req ipc.Request) error {
		handled <- struct{}{}
		<-release
		return nil
	})
	checkAddResult(t, input, invoke(t, "ADD", string(input), 0))
	select {
	case <-handled:
	default:
		t.Fatal("ADD did not reach the handler")
	}
}
