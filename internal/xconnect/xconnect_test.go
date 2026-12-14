package xconnect

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/philsphicas/console-xconnect/internal/cables"
)

const wait = 5 * time.Second

// standIn is a stand-in for a device or console server port: a Unix socket
// listener that hands accepted connections to the test.
type standIn struct {
	t     *testing.T
	path  string
	ln    net.Listener
	conns chan net.Conn
}

// socketDir returns a short temporary directory; t.TempDir paths can exceed
// the Unix socket path limit.
func socketDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "xc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func listen(t *testing.T, path string) *standIn {
	t.Helper()
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	s := &standIn{t: t, path: path, ln: ln, conns: make(chan net.Conn, 100)}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			s.conns <- c
		}
	}()
	t.Cleanup(s.close)
	return s
}

func (s *standIn) close() { _ = s.ln.Close() }

func (s *standIn) endpoint() cables.Endpoint {
	return cables.Endpoint{Type: cables.Unix, Address: s.path}
}

func (s *standIn) accept() net.Conn {
	s.t.Helper()
	select {
	case c := <-s.conns:
		s.t.Cleanup(func() { _ = c.Close() })
		return c
	case <-time.After(wait):
		s.t.Fatalf("%s: no connection", s.path)
		return nil
	}
}

// hold accepts connections in the background, never reading them, until the
// test ends.
func (s *standIn) hold() {
	stop := make(chan struct{})
	held := make(chan struct{})
	go func() {
		defer close(held)
		var conns []net.Conn
		for {
			select {
			case c := <-s.conns:
				conns = append(conns, c)
			case <-stop:
				for _, c := range conns {
					_ = c.Close()
				}
				return
			}
		}
	}()
	s.t.Cleanup(func() { close(stop); <-held })
}

func (s *standIn) expectNoConn(d time.Duration) {
	s.t.Helper()
	select {
	case c := <-s.conns:
		_ = c.Close()
		s.t.Fatalf("%s: unexpected connection", s.path)
	case <-time.After(d):
	}
}

func expectClosed(t *testing.T, c net.Conn) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(wait))
	// A reset (the peer closed with data unread) counts as closed.
	if _, err := io.ReadAll(c); errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal("connection was not closed")
	}
}

func expectLine(t *testing.T, c net.Conn, want string) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(wait))
	got, err := bufio.NewReader(c).ReadString('\n')
	if err != nil {
		t.Fatalf("reading %q: got %q, %v", want, got, err)
	}
	if got != want {
		t.Fatalf("read %q, want %q", got, want)
	}
}

func write(t *testing.T, c net.Conn, s string) {
	t.Helper()
	_ = c.SetWriteDeadline(time.Now().Add(wait))
	if _, err := io.WriteString(c, s); err != nil {
		t.Fatal(err)
	}
}

var testOpts = Options{
	DialTimeout: time.Second,
	MinBackoff:  10 * time.Millisecond,
	MaxBackoff:  50 * time.Millisecond,
}

// start runs one cable from a to z until the test ends.
func start(t *testing.T, a, z cables.Endpoint, opts Options) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		Run(ctx, []cables.Cable{{Line: 1, A: a, Z: z}}, opts)
		close(done)
	}()
	t.Cleanup(func() { stopRun(t, cancel, done) })
}

// stopRun cancels Run and waits, boundedly, for it to return.
func stopRun(t *testing.T, cancel context.CancelFunc, done <-chan struct{}) {
	t.Helper()
	cancel()
	select {
	case <-done:
	case <-time.After(wait):
		t.Error("Run did not return")
	}
}

func pair(t *testing.T) (a, z *standIn) {
	dir := socketDir(t)
	return listen(t, filepath.Join(dir, "a.sock")), listen(t, filepath.Join(dir, "z.sock"))
}

func TestCopiesBothWays(t *testing.T) {
	a, z := pair(t)
	start(t, a.endpoint(), z.endpoint(), testOpts)
	zc, ac := z.accept(), a.accept()

	write(t, ac, "from a\n")
	expectLine(t, zc, "from a\n")
	write(t, zc, "from z\n")
	expectLine(t, ac, "from z\n")
}

func TestDialsZBeforeA(t *testing.T) {
	a, z := pair(t)
	var (
		mu    sync.Mutex
		order []string
	)
	opts := testOpts
	opts.Dial = func(ctx context.Context, e cables.Endpoint) (io.ReadWriteCloser, error) {
		mu.Lock()
		order = append(order, e.Address)
		mu.Unlock()
		return Dial(ctx, e)
	}
	start(t, a.endpoint(), z.endpoint(), opts)
	z.accept()
	a.accept()

	mu.Lock()
	defer mu.Unlock()
	if want := []string{z.path, a.path}; fmt.Sprint(order) != fmt.Sprint(want) {
		t.Errorf("dial order %v, want %v", order, want)
	}
}

func TestLeavesAAloneWhileZIsDown(t *testing.T) {
	dir := socketDir(t)
	a := listen(t, filepath.Join(dir, "a.sock"))
	zPath := filepath.Join(dir, "z.sock")
	start(t, a.endpoint(), cables.Endpoint{Type: cables.Unix, Address: zPath}, testOpts)

	a.expectNoConn(200 * time.Millisecond)

	z := listen(t, zPath)
	z.accept()
	a.accept()
}

func TestReleasesZWhileAIsDown(t *testing.T) {
	dir := socketDir(t)
	z := listen(t, filepath.Join(dir, "z.sock"))
	aPath := filepath.Join(dir, "a.sock")
	start(t, cables.Endpoint{Type: cables.Unix, Address: aPath}, z.endpoint(), testOpts)

	// Z is connected, released when A fails, and retried.
	for range 3 {
		expectClosed(t, z.accept())
	}

	// Z connections from failed attempts may still be queued, so look for the
	// one that is cabled to A.
	a := listen(t, aPath)
	ac := a.accept()
	write(t, ac, "up\n")
	for {
		zc := z.accept()
		_ = zc.SetReadDeadline(time.Now().Add(wait))
		if line, _ := bufio.NewReader(zc).ReadString('\n'); line == "up\n" {
			break
		}
	}
}

func TestBoundsTheGapBetweenZAndA(t *testing.T) {
	a, z := pair(t)
	opts := testOpts
	opts.DialTimeout = 100 * time.Millisecond
	opts.Dial = func(ctx context.Context, e cables.Endpoint) (io.ReadWriteCloser, error) {
		if e.Address == a.path {
			<-ctx.Done() // A never answers.
			return nil, ctx.Err()
		}
		return Dial(ctx, e)
	}
	start(t, a.endpoint(), z.endpoint(), opts)

	zc := z.accept()
	begin := time.Now()
	expectClosed(t, zc)
	if held := time.Since(begin); held > time.Second {
		t.Errorf("Z held for %v while A was unreachable", held)
	}
}

func TestDisconnectClosesBothAndReconnects(t *testing.T) {
	for _, drop := range []string{"A", "Z"} {
		t.Run(drop, func(t *testing.T) {
			a, z := pair(t)
			start(t, a.endpoint(), z.endpoint(), testOpts)
			zc, ac := z.accept(), a.accept()

			dropped, other := ac, zc
			if drop == "Z" {
				dropped, other = zc, ac
			}
			_ = dropped.Close()
			expectClosed(t, other)

			zc, ac = z.accept(), a.accept()
			write(t, ac, "again\n")
			expectLine(t, zc, "again\n")
		})
	}
}

func TestDiscardsDataAtDisconnect(t *testing.T) {
	a, z := pair(t)
	staleSent := make(chan struct{})
	var attempts int
	opts := testOpts
	opts.Dial = func(ctx context.Context, e cables.Endpoint) (io.ReadWriteCloser, error) {
		if e.Address == a.path {
			attempts++
			if attempts == 1 {
				// Fail A only after Z has sent something.
				select {
				case <-staleSent:
					return nil, errors.New("A is down")
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
		}
		return Dial(ctx, e)
	}
	start(t, a.endpoint(), z.endpoint(), opts)

	zc := z.accept()
	write(t, zc, "stale\n")
	close(staleSent)
	expectClosed(t, zc)

	ac := a.accept()
	zc = z.accept()
	write(t, zc, "fresh\n")
	expectLine(t, ac, "fresh\n")
}

func TestBacksOffFromABusyListener(t *testing.T) {
	a, z := pair(t)
	var logs syncBuffer
	opts := testOpts
	opts.MaxBackoff = 100 * time.Millisecond
	opts.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	start(t, a.endpoint(), z.endpoint(), opts)

	// Z admits a connection and immediately closes it, like a busy console.
	count := 0
	deadline := time.After(time.Second)
	for {
		select {
		case c := <-z.conns:
			_ = c.Close()
			count++
			continue
		case c := <-a.conns:
			_ = c.Close()
			continue
		case <-deadline:
		}
		break
	}
	// 10ms doubling to 100ms allows about 13 attempts in a second.
	if count < 2 || count > 20 {
		t.Errorf("%d attempts in a second, want 2-20", count)
	}
	connected := func() int { return strings.Count(logs.String(), `msg="cable connected"`) }
	if n := strings.Count(logs.String(), `msg="cable disconnected"`); connected() != 1 || n != 1 {
		t.Errorf("%d attempts logged %d connects and %d disconnects, want 1 each:\n%s", count, connected(), n, logs.String())
	}

	// Once Z stays up, the connection is announced.
	a.hold()
	z.accept()
	for end := time.Now().Add(wait); connected() < 2 && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	if connected() != 2 {
		t.Errorf("a connection that stayed up was not announced:\n%s", logs.String())
	}
}

func TestStopClosesBoth(t *testing.T) {
	a, z := pair(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		Run(ctx, []cables.Cable{{Line: 1, A: a.endpoint(), Z: z.endpoint()}}, testOpts)
		close(done)
	}()
	zc, ac := z.accept(), a.accept()

	cancel()
	expectClosed(t, zc)
	expectClosed(t, ac)
	select {
	case <-done:
	case <-time.After(wait):
		t.Fatal("Run did not return")
	}
}

func TestRunsCablesIndependently(t *testing.T) {
	a1, z1 := pair(t)
	a2, z2 := pair(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		Run(ctx, []cables.Cable{
			{Line: 1, A: a1.endpoint(), Z: z1.endpoint()},
			{Line: 2, A: a2.endpoint(), Z: z2.endpoint()},
		}, testOpts)
		close(done)
	}()
	t.Cleanup(func() { stopRun(t, cancel, done) })

	z1c, a1c := z1.accept(), a1.accept()
	z2c, a2c := z2.accept(), a2.accept()

	_ = z1c.Close()
	expectClosed(t, a1c)

	write(t, z2c, "still up\n")
	expectLine(t, a2c, "still up\n")
}

func TestDialRejectsUnsupportedTypes(t *testing.T) {
	_, err := Dial(context.Background(), cables.Endpoint{Type: "tcp", Address: "x:1"})
	if err == nil || errors.Is(err, context.Canceled) {
		t.Fatalf("Dial(tcp) = %v, want an unsupported-type error", err)
	}
}

// syncBuffer is a bytes.Buffer safe for concurrent use.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestStalledEndDropsBytesAndStillSeesDisconnects(t *testing.T) {
	a, z := pair(t)
	var logs syncBuffer
	opts := testOpts
	opts.BufferSize = 4096
	opts.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	start(t, a.endpoint(), z.endpoint(), opts)
	zc, ac := z.accept(), a.accept()

	// A never reads. Z can still send far more than A's socket buffers and
	// the panel's buffer hold.
	sent := make(chan error, 1)
	go func() {
		_ = zc.SetWriteDeadline(time.Now().Add(wait))
		_, err := zc.Write(make([]byte, 8<<20))
		sent <- err
	}()
	select {
	case err := <-sent:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(wait):
		t.Fatal("Z was held up by A not reading")
	}

	// Z's disconnect is still noticed and A is unplugged.
	_ = zc.Close()
	expectClosed(t, ac)

	deadline := time.Now().Add(wait)
	for !strings.Contains(logs.String(), "cable disconnected") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	out := logs.String()
	for _, want := range []string{
		`msg="dropping bytes: A is not keeping up"`,
		`msg="cable disconnected" `,
		`dropped_to_a=`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("logs lack %q:\n%s", want, out)
		}
	}
}

func TestRateLimitsDropsAcrossReconnects(t *testing.T) {
	a, z := pair(t)
	var logs syncBuffer
	opts := testOpts
	opts.BufferSize = 4096
	opts.MaxBackoff = 100 * time.Millisecond
	opts.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	start(t, a.endpoint(), z.endpoint(), opts)

	// A never reads; Z overflows it on every connection, then hangs up.
	a.hold()
	count := 0
	deadline := time.After(time.Second)
	for {
		select {
		case c := <-z.conns:
			count++
			_ = c.SetWriteDeadline(time.Now().Add(wait))
			if _, err := c.Write(make([]byte, 2<<20)); err != nil {
				t.Fatalf("Z was held up by A not reading: %v", err)
			}
			_ = c.Close()
			continue
		case <-deadline:
		}
		break
	}

	out := logs.String()
	drops := strings.Count(out, `msg="dropping bytes: A is not keeping up"`)
	disconnects := strings.Count(out, `msg="cable disconnected"`)
	if count < 3 || drops != 1 || disconnects != 1 {
		t.Errorf("%d overflowing connections logged %d drop warnings and %d disconnects, want 1 each:\n%s", count, drops, disconnects, out)
	}
}

func TestLogsEachDialFailureOnce(t *testing.T) {
	var logs syncBuffer
	var attempts int
	opts := testOpts
	opts.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	opts.Dial = func(context.Context, cables.Endpoint) (io.ReadWriteCloser, error) {
		attempts++
		return nil, fmt.Errorf("failure %d", attempts%2)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		Run(ctx, []cables.Cable{{Line: 1, A: cables.Endpoint{Type: cables.Unix, Address: "/a"}, Z: cables.Endpoint{Type: cables.Unix, Address: "/z"}}}, opts)
		close(done)
	}()
	time.Sleep(500 * time.Millisecond)
	stopRun(t, cancel, done)

	if n := strings.Count(logs.String(), `msg="cable down"`); attempts < 4 || n != 2 {
		t.Errorf("%d alternating failures logged %d times, want 2:\n%s", attempts, n, logs.String())
	}
}

func TestStableConnectionResetsBackoff(t *testing.T) {
	dir := socketDir(t)
	a := listen(t, filepath.Join(dir, "a.sock"))
	zPath := filepath.Join(dir, "z.sock")
	var logs syncBuffer
	opts := testOpts
	opts.MaxBackoff = 500 * time.Millisecond
	opts.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	start(t, a.endpoint(), cables.Endpoint{Type: cables.Unix, Address: zPath}, opts)
	a.hold()

	// Failed attempts back off to the maximum.
	time.Sleep(time.Second)
	z := listen(t, zPath)
	zc := z.accept()

	// A connection that stays up resets the backoff, so a drop is redialled
	// well within the maximum.
	time.Sleep(opts.MaxBackoff + 100*time.Millisecond)
	_ = zc.Close()
	dropped := time.Now()
	z.accept()
	if d := time.Since(dropped); d >= opts.MaxBackoff/2 {
		t.Errorf("redialled after %v; want the backoff reset to %v", d, opts.MinBackoff)
	}

	// Both connections and the disconnect between them are logged at Info.
	connects := func() int { return strings.Count(logs.String(), `level=INFO msg="cable connected"`) }
	for end := time.Now().Add(wait); connects() < 2 && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	out := logs.String()
	if c, d := connects(), strings.Count(out, `level=INFO msg="cable disconnected"`); c != 2 || d != 1 {
		t.Errorf("logged %d connects and %d disconnects at Info, want 2 and 1:\n%s", c, d, out)
	}
}

func TestDiscardsQueuedDataWhenAConnectionDrops(t *testing.T) {
	a, z := pair(t)
	start(t, a.endpoint(), z.endpoint(), testOpts)
	zc, ac := z.accept(), a.accept()

	// A isn't reading, so Z's output backs up in the panel.
	_ = zc.SetWriteDeadline(time.Now().Add(wait))
	if _, err := zc.Write(bytes.Repeat([]byte("stale\n"), 1<<18)); err != nil {
		t.Fatal(err)
	}

	// A drops; none of the backlog reaches the next connection.
	_ = ac.Close()
	expectClosed(t, zc)
	zc, ac = z.accept(), a.accept()
	write(t, zc, "fresh\n")
	expectLine(t, ac, "fresh\n")
}
