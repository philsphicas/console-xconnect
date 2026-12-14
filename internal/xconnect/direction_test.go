package xconnect

import (
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestDropReporterLogsLateDropsWhenTheIntervalEnds(t *testing.T) {
	var logs syncBuffer
	r := newDropReporter(slog.New(slog.NewTextHandler(&logs, nil)), "A")
	r.interval = 100 * time.Millisecond
	t.Cleanup(r.flush)

	r.add(100)
	r.add(5)
	r.add(7)
	if got := logs.String(); strings.Count(got, "dropping bytes") != 1 || !strings.Contains(got, "bytes=100") {
		t.Fatalf("after a burst, want one report of 100 bytes:\n%s", got)
	}

	// No more drops arrive, but the rest are reported when the interval ends.
	for end := time.Now().Add(wait); !strings.Contains(logs.String(), "bytes=12") && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	if got := logs.String(); strings.Count(got, "dropping bytes") != 2 || !strings.Contains(got, "bytes=12") {
		t.Errorf("want the remaining 12 bytes reported when the interval ends:\n%s", got)
	}
}
