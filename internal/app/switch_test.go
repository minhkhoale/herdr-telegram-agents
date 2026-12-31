package app

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestIsAgentProcess(t *testing.T) {
	tests := []struct {
		name string
		args [][]byte
		kind string
		want bool
	}{
		{
			name: "direct binary",
			args: [][]byte{[]byte("/usr/local/bin/agy"), []byte("--dangerously-skip-permissions")},
			kind: "agy",
			want: true,
		},
		{
			name: "wrapped binary",
			args: [][]byte{[]byte("/usr/bin/node"), []byte("/home/user/.local/bin/agy"), []byte("--conversation"), []byte("abc")},
			kind: "agy",
			want: true,
		},
		{
			name: "shell only",
			args: [][]byte{[]byte("/bin/bash")},
			kind: "agy",
			want: false,
		},
		{
			name: "empty",
			args: nil,
			kind: "agy",
			want: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := isAgentProcess(tc.args, tc.kind); got != tc.want {
				t.Fatalf("isAgentProcess(%q, %q) = %v, want %v", tc.args, tc.kind, got, tc.want)
			}
		})
	}
}

func TestWaitForAgentExit_WaitsUntilProcessExits(t *testing.T) {
	origPoll, origTimeout, origSettle := switchExitPollInterval, switchExitTimeout, switchShellSettleDelay
	switchExitPollInterval = 10 * time.Millisecond
	switchExitTimeout = 200 * time.Millisecond
	switchShellSettleDelay = 5 * time.Millisecond
	defer func() {
		switchExitPollInterval = origPoll
		switchExitTimeout = origTimeout
		switchShellSettleDelay = origSettle
	}()

	// Use our own test binary's name as the "kind" so /proc/<self>/cmdline matches.
	selfPID := os.Getpid()
	selfName := ""
	if raw, err := os.ReadFile("/proc/self/cmdline"); err == nil && len(raw) > 0 {
		for idx, b := range raw {
			if b == 0 {
				raw = raw[:idx]
				break
			}
		}
		selfName = string(raw)
	}
	if selfName == "" {
		t.Skip("cannot read /proc/self/cmdline")
	}

	calls := 0
	in := &inbound{
		paneProcesses: func(ctx context.Context, paneID string) ([]int, error) {
			calls++
			if calls < 3 {
				return []int{selfPID}, nil
			}
			return nil, nil
		},
	}

	// Extract basename of selfName to match isAgentProcess.
	kind := selfName
	for idx := len(kind) - 1; idx >= 0; idx-- {
		if kind[idx] == '/' {
			kind = kind[idx+1:]
			break
		}
	}

	exited, err := in.waitForAgentExit(context.Background(), "pane-1", kind, switchExitTimeout)
	if err != nil {
		t.Fatalf("waitForAgentExit error: %v", err)
	}
	if !exited {
		t.Fatalf("expected exited=true once process disappeared")
	}
	if calls < 3 {
		t.Fatalf("expected at least 3 polls, got %d", calls)
	}
}

func TestWaitForAgentExit_TimeoutWhenStillRunning(t *testing.T) {
	origPoll, origTimeout, origSettle := switchExitPollInterval, switchExitTimeout, switchShellSettleDelay
	switchExitPollInterval = 10 * time.Millisecond
	switchExitTimeout = 50 * time.Millisecond
	switchShellSettleDelay = 5 * time.Millisecond
	defer func() {
		switchExitPollInterval = origPoll
		switchExitTimeout = origTimeout
		switchShellSettleDelay = origSettle
	}()

	selfPID := os.Getpid()
	raw, err := os.ReadFile("/proc/self/cmdline")
	if err != nil || len(raw) == 0 {
		t.Skip("cannot read /proc/self/cmdline")
	}
	for idx, b := range raw {
		if b == 0 {
			raw = raw[:idx]
			break
		}
	}
	kind := string(raw)
	for idx := len(kind) - 1; idx >= 0; idx-- {
		if kind[idx] == '/' {
			kind = kind[idx+1:]
			break
		}
	}

	in := &inbound{
		paneProcesses: func(ctx context.Context, paneID string) ([]int, error) {
			return []int{selfPID}, nil
		},
	}

	exited, err := in.waitForAgentExit(context.Background(), "pane-1", kind, switchExitTimeout)
	if err != nil {
		t.Fatalf("waitForAgentExit error: %v", err)
	}
	if exited {
		t.Fatalf("expected exited=false when process never exits")
	}
}
