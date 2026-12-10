package logistics

import (
	"ruehrstaat-backend/api/live"
	"ruehrstaat-backend/db"

	"github.com/gin-gonic/gin"
)

// GET /logistics/operations/:id/live: Server-Sent Events. "hello" on connect, "changed"
// when the operation's numbers may have changed, "bye" before the server ends the stream.
func liveOperation(c *gin.Context) {
	if _, ok := member(c); !ok {
		return
	}
	id, ok := parseID(c, "id")
	if !ok {
		return
	}
	if _, ok := findOperation(c, db.DB, id); !ok {
		return
	}
	live.Serve(c, id, nil)
}
