//go:build !linux

package peer

import "errors"

// 非 Linux 上只运行模拟 CNI 测试，不能从 prevResult 猜测实际 ifindex。
func Lookup(path, ifName string) (int, int, error) {
	return 0, 0, errors.New("Pod veth lookup requires Linux")
}
