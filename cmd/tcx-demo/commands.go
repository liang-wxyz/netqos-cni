package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"

	"netqos-cni/internal/dataplane"

	"github.com/cilium/ebpf"
)

const help = "set <速率 Mbit/s> <延迟 ms> | get | state | stats | delete | help | exit"

// 只有输入读取会阻塞。Map 操作始终在主协程串行执行，退出时不会与 Close 并发。
func runCLI(ctx context.Context, in io.Reader, out io.Writer, maps *dataplane.Maps, index uint32) error {
	scanner := bufio.NewScanner(in)
	lines := make(chan string)
	go func() {
		defer close(lines)
		for scanner.Scan() {
			select {
			case lines <- scanner.Text():
			case <-ctx.Done():
				return
			}
		}
	}()

	fmt.Fprintln(out, help)
	for {
		fmt.Fprint(out, "> ")
		select {
		case <-ctx.Done():
			return nil
		case line, ok := <-lines:
			if !ok {
				return scanner.Err()
			}
			line = strings.TrimSpace(line)
			if line == "exit" {
				return nil
			}
			if line == "" {
				continue
			}
			message, err := command(maps, index, strings.Fields(line))
			if err != nil {
				fmt.Fprintln(out, "操作失败：", err)
				continue
			}
			fmt.Fprintln(out, message)
		}
	}
}

func command(m *dataplane.Maps, index uint32, args []string) (string, error) {
	if args[0] == "set" {
		cfg, err := parseConfig(args[1:])
		if err != nil {
			return "", err
		}
		return "策略已写入", m.UpdateConfig(index, cfg)
	}
	if len(args) != 1 {
		return "", errors.New(help)
	}
	switch args[0] {
	case "get":
		cfg, err := m.LookupConfig(index)
		if errors.Is(err, ebpf.ErrKeyNotExist) {
			return "未配置策略", nil
		}
		return fmt.Sprintf("速率 %d B/s，固定延迟 %d ns", cfg.RateBytesPerSec, cfg.DelayNs), err
	case "state":
		state, err := m.LookupState(index)
		if errors.Is(err, ebpf.ErrKeyNotExist) {
			return "暂无调度时间表", nil
		}
		return fmt.Sprintf("t_last=%d ns（单调时钟）", state.NextAvailableNs), err
	case "stats":
		stats, err := m.LookupStats(index)
		return fmt.Sprintf("cas_failed=%d horizon_drops=%d tstamp_failed=%d",
			stats.CASFailed, stats.HorizonDrops, stats.TstampFailed), err
	case "delete":
		return "策略和时间表已清理，保留统计", m.DeleteConfig(index)
	case "help":
		return help, nil
	default:
		return "", errors.New(help)
	}
}

// CLI 输入十进制 Mbit/s 和 ms，Map 使用 B/s 和 ns。先检查再乘，避免溢出。
func parseConfig(args []string) (dataplane.Config, error) {
	const bytesPerMbit = 1_000_000 / 8
	const nsPerMs = 1_000_000
	if len(args) != 2 {
		return dataplane.Config{}, errors.New("用法：set <速率 Mbit/s> <延迟 ms>")
	}
	rate, err := strconv.ParseUint(args[0], 10, 64)
	if err != nil || rate > math.MaxUint64/bytesPerMbit {
		return dataplane.Config{}, errors.New("速率必须是可换算为 B/s 的非负整数")
	}
	delay, err := strconv.ParseUint(args[1], 10, 64)
	if err != nil || delay > math.MaxUint64/nsPerMs {
		return dataplane.Config{}, errors.New("延迟必须是可换算为 ns 的非负整数")
	}
	if rate == 0 && delay == 0 {
		return dataplane.Config{}, errors.New("解除策略请使用 delete")
	}
	return dataplane.Config{RateBytesPerSec: rate * bytesPerMbit, DelayNs: delay * nsPerMs}, nil
}
