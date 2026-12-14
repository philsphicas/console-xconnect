// Package xconnect joins the two ends of each cable and keeps them joined.
package xconnect

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/philsphicas/console-xconnect/internal/cables"
)

// DialFunc connects to an endpoint.
type DialFunc func(ctx context.Context, e cables.Endpoint) (io.ReadWriteCloser, error)

// Options tune the cross-connect. Zero values select the defaults.
type Options struct {
	// DialTimeout bounds each connection attempt. It also bounds how long Z
	// is held while A is being connected.
	DialTimeout time.Duration
	// MinBackoff and MaxBackoff bound the wait between attempts. The wait
	// doubles after each failed attempt or short-lived connection and returns
	// to MinBackoff after a connection lasts at least MaxBackoff.
	MinBackoff, MaxBackoff time.Duration
	// BufferSize is how many bytes may wait to be written to each end. If an
	// end stops reading, bytes beyond this are dropped rather than holding up
	// the other end.
	BufferSize int
	// Dial connects to an endpoint. The default is Dial.
	Dial DialFunc
	// Logger receives connect, disconnect and failure events.
	Logger *slog.Logger
}

// Defaults.
const (
	DefaultDialTimeout = 5 * time.Second
	DefaultMinBackoff  = 250 * time.Millisecond
	DefaultMaxBackoff  = 5 * time.Second
	DefaultBufferSize  = 1 << 20
)

func (o Options) withDefaults() Options {
	if o.DialTimeout <= 0 {
		o.DialTimeout = DefaultDialTimeout
	}
	if o.MinBackoff <= 0 {
		o.MinBackoff = DefaultMinBackoff
	}
	if o.MaxBackoff <= 0 {
		o.MaxBackoff = DefaultMaxBackoff
	}
	if o.MaxBackoff < o.MinBackoff {
		o.MaxBackoff = o.MinBackoff
	}
	if o.BufferSize <= 0 {
		o.BufferSize = DefaultBufferSize
	}
	if o.Dial == nil {
		o.Dial = Dial
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	return o
}

// Dial connects to an endpoint. Only unix endpoints are supported.
func Dial(ctx context.Context, e cables.Endpoint) (io.ReadWriteCloser, error) {
	switch e.Type {
	case cables.Unix:
		var d net.Dialer
		return d.DialContext(ctx, "unix", e.Address)
	default:
		return nil, fmt.Errorf("unsupported endpoint type %q", e.Type)
	}
}

// Run keeps every cable connected until ctx is done, then disconnects them all
// and returns.
//
// For each cable it connects Z first and then A, so that A (the console
// server's port) only sees a connection when the whole cable is up. Both ends
// are read continuously; bytes an end isn't keeping up with are buffered up to
// Options.BufferSize and dropped beyond that. If either end disconnects, or A
// can't be connected, both ends are closed, discarding any data in flight, and
// the cable is retried after a backoff.
func Run(ctx context.Context, cs []cables.Cable, opts Options) {
	opts = opts.withDefaults()
	var wg sync.WaitGroup
	for _, c := range cs {
		wg.Go(func() { runCable(ctx, c, opts) })
	}
	<-ctx.Done()
	wg.Wait()
}

func runCable(ctx context.Context, c cables.Cable, opts Options) {
	log := opts.Logger.With("line", c.Line, "a", c.A.String(), "z", c.Z.String())
	backoff := opts.MinBackoff
	lastFailure := ""

	for ctx.Err() == nil {
		up, end, err := connect(ctx, c, opts)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			// Log a failure once, not on every retry.
			if msg := end + ": " + err.Error(); msg != lastFailure {
				log.Warn("cable down", "end", end, "err", err)
				lastFailure = msg
			}
		} else {
			lastFailure = ""
			log.Info("cable connected")
			start := time.Now()
			reason := splice(ctx, up, opts, log)
			if ctx.Err() != nil {
				log.Info("cable disconnected", "reason", "shutting down")
				return
			}
			log.Info("cable disconnected", "reason", reason)
			if time.Since(start) >= opts.MaxBackoff {
				backoff = opts.MinBackoff
			}
		}

		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, opts.MaxBackoff)
	}
}

type ends struct {
	a, z io.ReadWriteCloser
}

// connect dials Z and then A. If A can't be connected, Z is closed. On
// failure it also returns which end failed.
func connect(ctx context.Context, c cables.Cable, opts Options) (ends, string, error) {
	z, err := dial(ctx, c.Z, opts)
	if err != nil {
		return ends{}, "Z", err
	}
	a, err := dial(ctx, c.A, opts)
	if err != nil {
		_ = z.Close()
		return ends{}, "A", err
	}
	return ends{a: a, z: z}, "", nil
}

func dial(ctx context.Context, e cables.Endpoint, opts Options) (io.ReadWriteCloser, error) {
	ctx, cancel := context.WithTimeout(ctx, opts.DialTimeout)
	defer cancel()
	return opts.Dial(ctx, e)
}

// splice copies between the ends until either disconnects or ctx is done,
// then closes both, discarding anything in flight. It returns why the
// connection ended.
func splice(ctx context.Context, e ends, opts Options, log *slog.Logger) string {
	toZ := newDirection("A", e.a, "Z", e.z, opts.BufferSize, log)
	toA := newDirection("Z", e.z, "A", e.a, opts.BufferSize, log)
	done := make(chan string, 4)
	for _, d := range []*direction{toZ, toA} {
		go d.read(done)
		go d.write(done)
	}

	pending := 4
	var reason string
	select {
	case reason = <-done:
		pending--
	case <-ctx.Done():
	}
	_ = e.a.Close()
	_ = e.z.Close()
	toZ.stop()
	toA.stop()
	for ; pending > 0; pending-- {
		<-done
	}

	if n := toA.droppedBytes(); n > 0 {
		reason += fmt.Sprintf("; %d bytes to A dropped", n)
	}
	if n := toZ.droppedBytes(); n > 0 {
		reason += fmt.Sprintf("; %d bytes to Z dropped", n)
	}
	return reason
}

func describe(end string, err error) string {
	if errors.Is(err, io.EOF) {
		return end + " closed"
	}
	return end + ": " + err.Error()
}
