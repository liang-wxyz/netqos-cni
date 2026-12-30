package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/containernetworking/cni/pkg/types"
)

// 父子进程运行同一个测试二进制，用 invoke 设置的环境变量区分角色。
func TestMain(m *testing.M) {
	if os.Getenv("NETQOS_TEST_PLUGIN") == "1" {
		debugLogPath = os.Getenv("NETQOS_TEST_LOG")
		socketPath = os.Getenv("NETQOS_TEST_SOCKET")
		// 只在测试子进程模拟 Linux 查询。用 7 区分内核 ifindex 和样本数组下标 2。
		lookupPeer = func(path, ifName string) (int, int, error) {
			if path != "/run/netns/test-pod" || ifName != "eth0" || os.Getenv("NETQOS_TEST_NO_PEER") == "1" {
				return 0, 0, os.ErrNotExist
			}
			return 7, 17, nil
		}
		main() // 子进程调用 main.go 中的插件入口。
		return
	}
	os.Exit(m.Run()) // 父进程运行测试用例，返回测试结果。
}

// invoke 模拟 containerd，通过环境变量和标准输入传入一次 CNI 请求。
func invoke(t *testing.T, command, input string, wantExit int) []byte {
	t.Helper()
	// os.Args[0] 是当前测试程序的路径，这里先准备命令。
	cmd := exec.CommandContext(t.Context(), os.Args[0])
	cmd.Env = []string{
		"NETQOS_TEST_PLUGIN=1",
		"NETQOS_TEST_LOG=" + debugLogPath,
		"NETQOS_TEST_SOCKET=" + testSocket,
		"NETQOS_TEST_NO_PEER=" + os.Getenv("NETQOS_TEST_NO_PEER"),
		"CNI_COMMAND=" + command,
		"CNI_CONTAINERID=sandbox-A",
		"CNI_IFNAME=eth0",
		"CNI_PATH=/opt/cni/bin",
	}
	if command == "ADD" {
		cmd.Env = append(cmd.Env, "CNI_NETNS=/run/netns/test-pod",
			"CNI_ARGS=K8S_POD_NAMESPACE=default;K8S_POD_NAME=demo;K8S_POD_UID=uid-A;OTHER=private")
	}
	cmd.Stdin = strings.NewReader(input)
	cmd.Stderr = os.Stderr
	// Output 启动子进程并等待结束。这里检查退出码，stdout 交给各用例检查。
	out, err := cmd.Output()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != wantExit {
		t.Fatalf("%s expected exit %d, got %v, stdout=%s", command, wantExit, err, out)
	}
	return out
}

// 默认不连接真实节点的 Agent，保证透传测试覆盖不可达场景。
var testSocket = "missing-test-agent.sock"

func TestDebugLog(t *testing.T) {
	old := debugLogPath
	t.Cleanup(func() { debugLogPath = old })
	debugLogPath = filepath.Join(t.TempDir(), "events.jsonl")
	input, err := os.ReadFile("testdata/add.json")
	if err != nil {
		t.Fatal(err)
	}
	want := invoke(t, "ADD", string(input), 0)
	if _, err := os.Stat(debugLogPath); !os.IsNotExist(err) {
		t.Fatal("debug logging must be off by default")
	}
	add := strings.Replace(string(input), "{", `{"debug":true,`, 1)
	if got := invoke(t, "ADD", add, 0); string(got) != string(want) {
		t.Fatalf("debug changed stdout: %s", got)
	}
	del := strings.Replace(configOnly, "{", `{"debug":true,`, 1)
	if out := invoke(t, "DEL", del, 0); len(out) != 0 {
		t.Fatalf("unexpected DEL stdout: %s", out)
	}
	data, err := os.ReadFile(debugLogPath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 || strings.Contains(string(data), "private") {
		t.Fatalf("unexpected log: %s", data)
	}
	for i, command := range []string{"ADD", "DEL"} {
		var event struct {
			Command, Netns string
			Pod            map[string]string
			PrevResult     map[string]any
		}
		if err := json.Unmarshal([]byte(lines[i]), &event); err != nil || event.Command != command {
			t.Fatal(lines[i])
		}
		if i == 0 && (event.Pod["K8S_POD_UID"] != "uid-A" || event.PrevResult["interfaces"] == nil || event.PrevResult["ips"] == nil) {
			t.Fatal(lines[i])
		}
		if i == 1 && (event.Netns != "" || event.PrevResult != nil || len(event.Pod) != 0) {
			t.Fatal(lines[i])
		}
	}
	// 日志路径不可写时，ADD 仍需成功透传。
	debugLogPath = t.TempDir()
	if got := invoke(t, "ADD", add, 0); string(got) != string(want) {
		t.Fatalf("failed log write changed stdout: %s", got)
	}
}

// 正常 ADD 应成功退出，stdout 只包含上游的 prevResult。
func TestAddPreservesResult(t *testing.T) {
	input, err := os.ReadFile("testdata/add.json")
	if err != nil {
		t.Fatal(err)
	}
	checkAddResult(t, input, invoke(t, "ADD", string(input), 0))
}

func checkAddResult(t *testing.T, input, out []byte) {
	t.Helper()
	var conf struct {
		PrevResult map[string]any `json:"prevResult"`
	}
	if err := json.Unmarshal(input, &conf); err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("expected a single JSON result: %v, stdout=%s", err, out)
	}
	// 比较解析后的内容，忽略 JSON 缩进和字段顺序。
	if !reflect.DeepEqual(got, conf.PrevResult) {
		t.Fatalf("result changed: got %s, want %+v", out, conf.PrevResult)
	}
}

const configOnly = `{"cniVersion":"1.0.0","name":"test-net","type":"netqos-cni"}`

// ADD 缺少 prevResult 或其格式错误时，应以退出码 1 返回 CNI 配置错误。
func TestAddRequiresPrevResult(t *testing.T) {
	for _, input := range []string{
		configOnly,
		`{"cniVersion":"1.0.0","name":"test-net","type":"netqos-cni","prevResult":{"ips":"invalid"}}`,
	} {
		out := invoke(t, "ADD", input, 1)
		var result types.Error
		if err := json.Unmarshal(out, &result); err != nil ||
			result.Code != types.ErrInvalidNetworkConfig || !strings.Contains(result.Msg, "prevResult") {
			t.Fatalf("expected CNI prevResult error, stdout=%s", out)
		}
	}
}

// 不传 CNI_NETNS，连续调用两次 DEL，都应成功退出且 stdout 为空。
func TestRepeatedDelWithoutNetNS(t *testing.T) {
	for range 2 {
		if out := invoke(t, "DEL", configOnly, 0); len(out) != 0 {
			t.Fatalf("unexpected DEL stdout: %s", out)
		}
	}
}
