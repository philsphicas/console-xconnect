package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"
)

func env(vars map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := vars[k]
		return v, ok
	}
}

func TestRunRejectsConfig(t *testing.T) {
	tests := []struct {
		name string
		vars map[string]string
		want string
	}{
		{
			name: "unset",
			want: "console-xconnect: XC_CABLES is not set\n",
		},
		{
			name: "invalid",
			vars: map[string]string{"XC_CABLES": "og1/port01 ceos1/console\nog1/port02\nog1/port03 og1/port01\n"},
			want: "console-xconnect: invalid XC_CABLES:\n" +
				"  line 2: expected 2 fields (A Z), got 1\n" +
				"  line 3: unix:/consoles/og1/port01.sock is already used on line 1\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stderr bytes.Buffer
			if code := run(context.Background(), env(tt.vars), &stderr); code != 2 {
				t.Errorf("exit code %d, want 2", code)
			}
			if got := stderr.String(); got != tt.want {
				t.Errorf("stderr:\n got %q\nwant %q", got, tt.want)
			}
		})
	}
}

func TestRunIdlesWithNoCables(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var stderr bytes.Buffer
	done := make(chan int)
	go func() { done <- run(ctx, env(map[string]string{"XC_CABLES": "# nothing cabled\n"}), &stderr) }()

	select {
	case code := <-done:
		t.Fatalf("run returned %d before it was stopped", code)
	case <-time.After(100 * time.Millisecond):
	}
	cancel()
	if code := <-done; code != 0 {
		t.Errorf("exit code %d, want 0", code)
	}
	if !strings.Contains(stderr.String(), "XC_CABLES has no cables; idling") {
		t.Errorf("stderr lacks the no-cables warning:\n%s", stderr.String())
	}
}
