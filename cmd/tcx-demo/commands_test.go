package main

import (
	"context"
	"strings"
	"testing"

	"netqos-cni/internal/dataplane"
)

func TestSetUnits(t *testing.T) {
	for input, want := range map[string]dataplane.Config{
		"100 0": {RateBytesPerSec: 12_500_000},
		"10 50": {RateBytesPerSec: 1_250_000, DelayNs: 50_000_000},
		"0 50":  {DelayNs: 50_000_000},
	} {
		got, err := parseConfig(strings.Fields(input))
		if err != nil || got != want {
			t.Errorf("%s: got %+v, %v", input, got, err)
		}
	}
}

func TestInvalidSet(t *testing.T) {
	for _, input := range []string{"", "100", "100 1 2", "-1 0", "0 0", "100M 0", "1 0.5",
		"147573952589677 0", "1 18446744073710"} {
		if _, err := parseConfig(strings.Fields(input)); err == nil {
			t.Errorf("accepted %q", input)
		}
	}
}

func TestCLIRecoversAndExits(t *testing.T) {
	var output strings.Builder
	input := strings.NewReader("set 0 0\nhelp\nexit\nget\n")
	if err := runCLI(t.Context(), input, &output, nil, 7); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "解除策略") || strings.Count(output.String(), help) != 2 {
		t.Fatal(output.String())
	}
}

func TestCLIEndOfInput(t *testing.T) {
	var output strings.Builder
	if err := runCLI(context.Background(), strings.NewReader(""), &output, nil, 7); err != nil {
		t.Fatal(err)
	}
}
