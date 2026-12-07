package colonisation

import (
	"io"
	"net/http"
	"time"

	"ruehrstaat-backend/db"
	"ruehrstaat-backend/services/colonisation"

	"github.com/gin-gonic/gin"
)

// The stream only says "look again"; the page then loads the project as usual. That keeps one
// way to read a project and makes a missed notice harmless.
var (
	// The stream ends after this long; the page reconnects with a fresh token, so a revoked
	// session stops getting notices.
	streamFor = 10 * time.Minute
	// Comment lines keep proxies from closing an idle stream.
	pingEvery = 25 * time.Second
	// Notices within this window become one, so a burst of uploads loads the page once.
	coalesce = 500 * time.Millisecond
)

// GET /colonisation/projects/:id/live: Server-Sent Events. "hello" on connect, "changed"
// when the project's numbers may have changed, "bye" before the server ends the stream.
func liveProject(c *gin.Context) {
	if _, ok := member(c); !ok {
		return
	}
	id, ok := parseID(c, "id")
	if !ok {
		return
	}
	if _, ok := findProject(c, db.DB, id); !ok {
		return
	}
	changed, stop := colonisation.Subscribe(id)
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

	ping := time.NewTicker(pingEvery)
	defer ping.Stop()
	end := time.NewTimer(streamFor)
	defer end.Stop()
	var pending <-chan time.Time
	for {
		select {
		case <-c.Request.Context().Done():
			return
		case <-colonisation.Closing():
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
				pending = time.After(coalesce)
			}
		case <-pending:
			pending = nil
			if !write("event: changed\ndata: {}\n\n") {
				return
			}
		}
	}
}
