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

// dropReporter logs bytes dropped on their way to one end of a cable, at
// most once per interval across all of the cable's connections. Drops that
// arrive within the interval are logged when it ends.
type dropReporter struct {
	log      *slog.Logger
	msg      string
	interval time.Duration

	mu       sync.Mutex
	unlogged int64
	lastLog  time.Time
	pending  *time.Timer
}

func newDropReporter(log *slog.Logger, dstName string) *dropReporter {
	return &dropReporter{log: log, msg: "dropping bytes: " + dstName + " is not keeping up", interval: dropLogInterval}
}

// add records n dropped bytes. They are logged now if the interval has
// passed since the last report, and otherwise when it does.
func (r *dropReporter) add(n int64) {
	// Reports are logged under the lock so that flush waits for them.
	r.mu.Lock()
	defer r.mu.Unlock()
	r.unlogged += n
	if r.unlogged == 0 {
		return
	}
	if wait := r.interval - time.Since(r.lastLog); wait > 0 {
		if r.pending == nil {
			r.pending = time.AfterFunc(wait, r.catchUp)
		}
		return
	}
	r.log.Warn(r.msg, "bytes", r.unlogged)
	r.unlogged, r.lastLog = 0, time.Now()
}

func (r *dropReporter) catchUp() {
	r.mu.Lock()
	r.pending = nil
	r.mu.Unlock()
	r.add(0)
}

// flush logs any bytes not yet logged and cancels the pending report.
func (r *dropReporter) flush() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pending != nil {
		r.pending.Stop()
		r.pending = nil
	}
	if r.unlogged > 0 {
		r.log.Warn(r.msg, "bytes", r.unlogged)
	}
	r.unlogged, r.lastLog = 0, time.Now()
}

// direction carries bytes one way across a cable. A reader reads the source
// continuously into a bounded queue and a writer drains the queue into the
// destination, so a destination that stops reading never stops the source
// being read (and its disconnect being noticed). Once the queue is full,
// further bytes are dropped, as a UART without flow control would.
type direction struct {
	src, dst         io.ReadWriter
	srcName, dstName string
	limit            int
	drops            *dropReporter

	mu       sync.Mutex
	ready    *sync.Cond
	queue    []byte
	inFlight int
	stopped  bool
	dropped  int64
}

func newDirection(srcName string, src io.ReadWriter, dstName string, dst io.ReadWriter, limit int, drops *dropReporter) *direction {
	d := &direction{src: src, dst: dst, srcName: srcName, dstName: dstName, limit: limit, drops: drops}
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
	drop := int64(len(p) - n)
	d.dropped += drop
	d.mu.Unlock()

	if n > 0 {
		d.ready.Signal()
	}
	if drop > 0 {
		d.drops.add(drop)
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
