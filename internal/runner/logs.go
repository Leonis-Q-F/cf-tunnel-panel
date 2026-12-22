package runner

import (
	"bytes"
	"strings"
	"sync"

	"cf-tunnel-panel/internal/crypto"
	"cf-tunnel-panel/internal/store"

	cf "cf-tunnel-panel/internal/cloudflare"
)

type Event struct {
	Kind string
	Data cf.M
}
type Logs struct {
	BootID        string
	mu            sync.Mutex
	ring          []cf.M
	capacity, seq int
	listeners     map[chan Event]bool
	red           *crypto.Redactor
}

func (l *Logs) publish(event Event) {
	for ch := range l.listeners {
		select {
		case ch <- event:
		default:
			close(ch)
			delete(l.listeners, ch)
		}
	}
}

func (l *Logs) Subscribe() (<-chan Event, func()) {
	ch := make(chan Event, 64)
	l.mu.Lock()
	l.listeners[ch] = true
	l.mu.Unlock()
	return ch, func() { l.mu.Lock(); delete(l.listeners, ch); l.mu.Unlock() }
}

func (l *Logs) Tail(n int) []cf.M {
	l.mu.Lock()
	defer l.mu.Unlock()
	count := min(n, len(l.ring))
	out := make([]cf.M, count)
	for i := range out {
		out[i] = l.ring[(l.seq-count+i)%l.capacity]
	}
	return out
}

func (l *Logs) line(stream, msg string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	level := "info"
	if strings.Contains(strings.ToLower(msg), "err") {
		level = "error"
	} else if strings.Contains(strings.ToLower(msg), "warn") {
		level = "warn"
	}
	row := cf.M{
		"boot_id": l.BootID, "seq": l.seq + 1,
		"timestamp": store.Now(),
		"stream":    stream,
		"level":     level,
		"message":   l.red.Log(msg),
	}
	if len(l.ring) < l.capacity {
		l.ring = append(l.ring, row)
	} else {
		l.ring[l.seq%l.capacity] = row
	}
	l.seq++
	l.publish(Event{"log", row})
}

type writer struct {
	logs   *Logs
	stream string
	buf    []byte
	drop   bool
}

func (w *writer) Write(b []byte) (int, error) {
	n := len(b)
	for len(b) > 0 {
		part, rest, found := bytes.Cut(b, []byte{'\n'})
		if len(w.buf)+len(part) > crypto.MaxLine {
			w.drop = true
		}
		if !w.drop {
			w.buf = append(w.buf, part...)
		}
		if found {
			w.flush()
		}
		b = rest
	}
	return n, nil
}

func (w *writer) flush() {
	if !w.drop && len(w.buf) > 0 {
		w.logs.line(w.stream, string(w.buf))
	}
	w.buf = w.buf[:0]
	w.drop = false
}
