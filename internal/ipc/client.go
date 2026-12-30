package ipc

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"time"
)

const (
	SocketPath = "/run/netqos/agent.sock"
	Timeout    = time.Second
	maxMessage = 16 << 10 // 每次解码最多从连接读取 16 KiB。
)

// Notify 发出请求，一次短连接只发一条请求。建连和读写共享总时限。
func Notify(path string, req Request, timeout time.Duration) error {
	if err := req.Validate(); err != nil {
		return err
	}
	// Dialer.Deadline 限制建立连接的等待时间。连接建立后，再用同一个绝对时间
	// 设置读写截止时间，避免连接、发送、接收三个阶段各等完整的一秒。
	deadline := time.Now().Add(timeout)
	dialer := net.Dialer{Deadline: deadline}
	conn, err := dialer.Dial("unix", path)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err = conn.SetDeadline(deadline); err != nil {
		return err
	}
	if err = json.NewEncoder(conn).Encode(req); err != nil {
		return err
	}

	// 等 Agent 对本次请求回一个 JSON。若此处超时，请求可能已经在 Agent 端生效。
	var resp Response
	if err = json.NewDecoder(io.LimitReader(conn, maxMessage)).Decode(&resp); err != nil {
		return fmt.Errorf("read response: %w", err)
	}
	if err = resp.Validate(); err != nil {
		return err
	}
	// Validate 通过只说明响应格式合法。Agent 仍可能明确拒绝这次操作。
	if !resp.Success {
		return fmt.Errorf("agent: %s", resp.Error)
	}
	return nil
}
