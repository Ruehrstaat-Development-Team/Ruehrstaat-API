package logistics

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ruehrstaat-backend/api/live"
	"ruehrstaat-backend/services/logistics"
)

func TestLiveStreamSaysWhenToLookAgain(t *testing.T) {
	w := newWorld(t)
	w.ok(w.app(w.hauler, "/logistics/connector/depot", depot))
	project := w.ok(w.web(w.owner, http.MethodPost, "/logistics/operations", `{"siteMarketId":"3960461314"}`))
	id := project["id"].(string)

	defer func(f, p, c time.Duration) { live.StreamFor, live.PingEvery, live.Coalesce = f, p, c }(live.StreamFor, live.PingEvery, live.Coalesce)
	live.StreamFor, live.PingEvery, live.Coalesce = 2*time.Second, 300*time.Millisecond, 50*time.Millisecond

	server := httptest.NewServer(w.router)
	defer server.Close()
	if code, _ := w.web(w.outside, http.MethodGet, "/logistics/operations/"+id+"/live", ""); code != http.StatusForbidden {
		t.Fatalf("outsider's stream: %d", code)
	}

	req, _ := http.NewRequest(http.MethodGet, server.URL+"/v1/logistics/operations/"+id+"/live", nil)
	req.Header.Set("User-Agent", "Mozilla/5.0")
	req.Header.Set("Origin", "https://app.example")
	req.Header.Set("Authorization", "Bearer "+w.hauler.web)
	req.AddCookie(&http.Cookie{Name: "refresh_token", Value: w.hauler.refresh})
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("stream: %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}

	lines := make(chan string, 64)
	go func() {
		scanner := bufio.NewScanner(res.Body)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
		close(lines)
	}()
	next := func(want string) {
		t.Helper()
		deadline := time.After(3 * time.Second)
		for {
			select {
			case line, ok := <-lines:
				if !ok {
					t.Fatalf("stream ended before %q", want)
				}
				if line == want {
					return
				}
			case <-deadline:
				t.Fatalf("no %q", want)
			}
		}
	}
	next("event: hello")

	// Two uploads close together are one notice.
	w.ok(w.app(w.hauler, "/logistics/connector/depot", strings.Replace(depot, `"provided":1232`, `"provided":1300`, 1)))
	w.ok(w.app(w.hauler, "/logistics/connector/depot", strings.Replace(strings.Replace(depot, `"provided":1232`, `"provided":1400`, 1), "16:52:07", "16:52:22", 1)))
	next("event: changed")
	next(": ping")
	next("event: bye")
}

func TestNoticesTravelThroughRedis(t *testing.T) {
	w := newWorld(t) // with miniredis
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	logistics.StartBridge(ctx)
	if !logistics.Bridged() {
		t.Fatal("not listening on Redis")
	}

	project := w.ok(w.web(w.owner, http.MethodPost, "/logistics/operations", `{"name":"Next","targets":[{"commodity":"steel","required":10}]}`))
	id := project["id"].(string)
	changed, stop := logistics.Subscribe(mustUUID(t, id))
	defer stop()
	w.ok(w.web(w.hauler, http.MethodPut, "/logistics/operations/"+id+"/participants/me", ""))
	select {
	case <-changed:
	case <-time.After(2 * time.Second):
		t.Fatal("no notice through Redis")
	}
}
