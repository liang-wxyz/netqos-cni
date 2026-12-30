package ipc

import (
	"encoding/json"
	"testing"
)

func TestAddRequest(t *testing.T) {
	// 取自 M2-A 的接口样本，协议中的 podIP 已去掉 /24。
	const input = `{
		"command":"ADD","containerID":"sandbox-A","ifName":"eth0",
		"podUID":"uid-A","podName":"qos-test","podNamespace":"default",
		"podIP":"10.42.0.9","hostVeth":"veth6cfeb992","hostIfIndex":8,"podIfIndex":2
	}`
	var got Request
	if err := json.Unmarshal([]byte(input), &got); err != nil {
		t.Fatal(err)
	}
	want := Request{
		Command: CommandAdd, ContainerID: "sandbox-A", IfName: "eth0",
		PodUID: "uid-A", PodName: "qos-test", PodNamespace: "default",
		PodIP: "10.42.0.9", HostVeth: "veth6cfeb992", HostIfIndex: 8, PodIfIndex: 2,
	}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if err := got.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestMinimalDelRequest(t *testing.T) {
	req := Request{Command: CommandDel, ContainerID: "sandbox-A", IfName: "eth0"}
	if err := req.Validate(); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(req)
	if err != nil || string(data) != `{"command":"DEL","containerID":"sandbox-A","ifName":"eth0"}` {
		t.Fatalf("DEL = %s, err = %v", data, err)
	}
}

func TestRequestValidation(t *testing.T) {
	add := Request{
		Command: CommandAdd, ContainerID: "sandbox-A", IfName: "eth0",
		HostVeth: "veth6cfeb992", HostIfIndex: 8, PodIfIndex: 2,
	}
	if err := add.Validate(); err != nil {
		t.Fatalf("ADD without Pod metadata: %v", err)
	}
	for name, change := range map[string]func(*Request){
		"unknown command":    func(r *Request) { r.Command = "CHECK" },
		"missing veth":       func(r *Request) { r.HostVeth = "" },
		"missing host index": func(r *Request) { r.HostIfIndex = 0 },
		"invalid host index": func(r *Request) { r.HostIfIndex = -1 },
		"missing pod index":  func(r *Request) { r.PodIfIndex = 0 },
		"invalid pod index":  func(r *Request) { r.PodIfIndex = -1 },
		"CIDR":               func(r *Request) { r.PodIP = "10.42.0.9/24" },
		"IPv6":               func(r *Request) { r.PodIP = "::1" },
	} {
		req := add
		change(&req)
		if req.Validate() == nil {
			t.Errorf("accepted %s", name)
		}
	}
	for _, command := range []string{CommandAdd, CommandDel} {
		req := add
		req.Command, req.ContainerID = command, ""
		if req.Validate() == nil {
			t.Errorf("%s accepted empty containerID", command)
		}
		req.ContainerID, req.IfName = "sandbox-A", " "
		if req.Validate() == nil {
			t.Errorf("%s accepted blank ifName", command)
		}
	}
}

func TestResponse(t *testing.T) {
	for resp, want := range map[Response]string{
		{Success: true}:         `{"success":true}`,
		{Error: "veth missing"}: `{"success":false,"error":"veth missing"}`,
	} {
		if err := resp.Validate(); err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(resp)
		if err != nil || string(data) != want {
			t.Errorf("got %s, %v, want %s", data, err, want)
		}
	}
	for _, resp := range []Response{{}, {Success: true, Error: "unexpected"}} {
		if resp.Validate() == nil {
			t.Errorf("accepted %+v", resp)
		}
	}
}
