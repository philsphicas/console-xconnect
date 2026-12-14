package xconnect

import (
	"io"
	"log/slog"
	"sync"
	"time"
)

const (
	// dropLogInterval limits how often dropped bytes are logged.
	dropLogInterval = 10 * time.Second
	// writeChunk is the most written to an end at once.
	writeChunk = 32 * 1024
)

// direction carries bytes one way across a cable. A reader reads the source
// continuously into a bounded queue and a writer drains the queue into the
// destination, so a destination that stops reading never stops the source
// being read (and its disconnect being noticed). Once the queue is full,
// further bytes are dropped, as a UART without flow control would.
type direction struct {
	src, dst         io.ReadWriter
	srcName, dstName string
	limit            int
	log              *slog.Logger

	mu       sync.Mutex
	ready    *sync.Cond
	queue    []byte
	inFlight int
	stopped  bool
	dropped  int64
	unlogged int64
	lastLog  time.Time
}

func newDirection(srcName string, src io.ReadWriter, dstName string, dst io.ReadWriter, limit int, log *slog.Logger) *direction {
	d := &direction{src: src, dst: dst, srcName: srcName, dstName: dstName, limit: limit, log: log}
	d.ready = sync.NewCond(&d.mu)
	return d
}

// read reads the source until it fails, then reports why.
func (d *direction) read(done chan<- string) {
	buf := make([]byte, writeChunk)
	for {
		n, err := d.src.Read(buf)
		if n > 0 {
			d.enqueue(buf[:n])
		}
		if err != nil {
			done <- describe(d.srcName, err)
			return
		}
	}
}

func (d *direction) enqueue(p []byte) {
	d.mu.Lock()
	n := min(len(p), max(d.limit-len(d.queue)-d.inFlight, 0))
	d.queue = append(d.queue, p[:n]...)
	var report int64
	if drop := int64(len(p) - n); drop > 0 {
		d.dropped += drop
		d.unlogged += drop
		if now := time.Now(); now.Sub(d.lastLog) >= dropLogInterval {
			report, d.unlogged, d.lastLog = d.unlogged, 0, now
		}
	}
	d.mu.Unlock()

	if n > 0 {
		d.ready.Signal()
	}
	if report > 0 {
		d.log.Warn("dropping bytes: "+d.dstName+" is not keeping up", "bytes", report)
	}
}

// write drains the queue into the destination until the write fails, and
// reports why, or until stop is called, and reports "".
func (d *direction) write(done chan<- string) {
	var out []byte
	for {
		d.mu.Lock()
		for len(d.queue) == 0 && !d.stopped {
			d.ready.Wait()
		}
		if d.stopped {
			d.mu.Unlock()
			done <- ""
			return
		}
		out, d.queue = d.queue, out[:0]
		d.inFlight = len(out)
		d.mu.Unlock()

		// Write in chunks, freeing buffer space as each one is written.
		for p := out; len(p) > 0; {
			n, err := d.dst.Write(p[:min(len(p), writeChunk)])
			p = p[n:]
			d.mu.Lock()
			d.inFlight -= n
			d.mu.Unlock()
			if err != nil {
				done <- describe(d.dstName, err)
				return
			}
		}
	}
}

// stop wakes the writer and makes it return. Queued bytes are discarded.
func (d *direction) stop() {
	d.mu.Lock()
	d.stopped = true
	d.mu.Unlock()
	d.ready.Broadcast()
}

func (d *direction) droppedBytes() int64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.dropped
}
