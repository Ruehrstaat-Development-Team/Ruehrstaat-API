package authtest

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// StubDiscord answers the test's requests to discord.com: every code exchanges for a token, and
// the Discord account behind it is user, the JSON of GET /api/users/@me. It swaps
// http.DefaultTransport, so tests using it must not run in parallel.
func StubDiscord(t *testing.T, user string) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/oauth2/token":
			if r.ParseForm() != nil || r.PostForm.Get("code") == "" || r.PostForm.Get("code_verifier") == "" {
				http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
				return
			}
			_, _ = io.WriteString(w, `{"access_token":"discord-token","token_type":"Bearer","expires_in":3600}`)
		case "/api/users/@me":
			if r.Header.Get("Authorization") != "Bearer discord-token" {
				http.Error(w, `{"message":"401: Unauthorized"}`, http.StatusUnauthorized)
				return
			}
			_, _ = io.WriteString(w, user)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	previous := http.DefaultTransport
	http.DefaultTransport = discordTransport{target: target, next: previous}
	t.Cleanup(func() { http.DefaultTransport = previous })
}

// discordTransport sends requests for discord.com to the stub.
type discordTransport struct {
	target *url.URL
	next   http.RoundTripper
}

func (d discordTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host == "discord.com" {
		r = r.Clone(r.Context())
		r.URL.Scheme, r.URL.Host, r.Host = d.target.Scheme, d.target.Host, ""
	}
	return d.next.RoundTrip(r)
}
