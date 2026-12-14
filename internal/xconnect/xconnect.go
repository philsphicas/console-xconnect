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
// server's port) only sees a connection when the whole cable is up. If either
// end disconnects, or A can't be connected, both ends are closed, discarding
// any data in flight, and the cable is retried after a backoff.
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
			reason := splice(ctx, up)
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
// then closes both. It returns why the connection ended.
func splice(ctx context.Context, e ends) string {
	done := make(chan string, 2)
	go func() { done <- pipe("A", e.a, "Z", e.z) }()
	go func() { done <- pipe("Z", e.z, "A", e.a) }()

	var reason string
	select {
	case reason = <-done:
	case <-ctx.Done():
	}
	_ = e.a.Close()
	_ = e.z.Close()
	if reason == "" {
		<-done
	}
	<-done
	return reason
}

// pipe copies from src to dst until either fails, and describes the failure.
func pipe(srcName string, src io.Reader, dstName string, dst io.Writer) string {
	buf := make([]byte, 32*1024)
	for {
		n, rerr := src.Read(buf)
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return describe(dstName, werr)
			}
		}
		if rerr != nil {
			return describe(srcName, rerr)
		}
	}
}

func describe(end string, err error) string {
	if errors.Is(err, io.EOF) {
		return end + " closed"
	}
	return end + ": " + err.Error()
}
