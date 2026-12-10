// Package live serves the Server-Sent Events streams that tell a page to look again. A stream
// only says "look again"; the page then loads what it shows as usual. That keeps one way to
// read everything and makes a missed notice harmless.
package live

import (
	"io"
	"net/http"
	"sync"
	"time"

	"ruehrstaat-backend/errors"
	"ruehrstaat-backend/services/live"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

var (
	// The stream ends after this long; the page reconnects, with a fresh token where it needs
	// one, so a revoked session stops getting notices.
	StreamFor = 10 * time.Minute
	// Comment lines keep proxies from closing an idle stream.
	PingEvery = 25 * time.Second
	// Notices within this window become one, so a burst of uploads loads the page once.
	Coalesce = 500 * time.Millisecond
)

var ErrPackageLive = errors.NewPackage("Live", "LV")

// ErrTooManyStreams answers a client that holds too many open public streams.
var ErrTooManyStreams = errors.New(4001, *ErrPackageLive, 429, "", "Too many open live streams")

// Limit caps how many streams one client IP may hold open at once. Public streams need no
// sign-in, so this keeps one visitor from holding the server's connections.
type Limit struct {
	PerIP int
	mu    sync.Mutex
	open  map[string]int
}

func (l *Limit) acquire(ip string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.open == nil {
		l.open = map[string]int{}
	}
	if l.open[ip] >= l.PerIP {
		return false
	}
	l.open[ip]++
	return true
}

func (l *Limit) release(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.open[ip]--; l.open[ip] <= 0 {
		delete(l.open, ip)
	}
}

// Serve streams key's notices: "hello" on connect, "changed" when what the page shows may have
// changed, "bye" before the server ends the stream. limit may be nil. The caller has checked
// that the client may see key.
func Serve(c *gin.Context, key uuid.UUID, limit *Limit) {
	if limit != nil {
		ip := c.ClientIP()
		if !limit.acquire(ip) {
			errors.ReturnWithError(c, ErrTooManyStreams)
			return
		}
		defer limit.release(ip)
	}

	changed, stop := live.Subscribe(key)
	defer stop()

	header := c.Writer.Header()
	header.Set("Content-Type", "text/event-stream")
	header.Set("Cache-Control", "no-cache")
	header.Set("Connection", "keep-alive")
	header.Set("X-Accel-Buffering", "no") // nginx: don't buffer
	c.Status(http.StatusOK)

	write := func(text string) bool {
		if _, err := io.WriteString(c.Writer, text); err != nil {
			return false
		}
		c.Writer.Flush()
		return true
	}
	if !write("event: hello\ndata: {}\n\n") {
		return
	}

	ping := time.NewTicker(PingEvery)
	defer ping.Stop()
	end := time.NewTimer(StreamFor)
	defer end.Stop()
	var pending <-chan time.Time
	for {
		select {
		case <-c.Request.Context().Done():
			return
		case <-live.Closing():
			write("event: bye\ndata: {}\n\n")
			return
		case <-end.C:
			write("event: bye\ndata: {}\n\n")
			return
		case <-ping.C:
			if !write(": ping\n\n") {
				return
			}
		case <-changed:
			if pending == nil {
				pending = time.After(Coalesce)
			}
		case <-pending:
			pending = nil
			if !write("event: changed\ndata: {}\n\n") {
				return
			}
		}
	}
}
