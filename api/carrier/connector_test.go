package carrier

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ruehrstaat-backend/auth"
	"ruehrstaat-backend/auth/authtest"
	"ruehrstaat-backend/db/entities"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/lib/pq"
)

func TestConnectorWriteAllowed(t *testing.T) {
	owner := &entities.User{ID: uuid.New()}
	admin := &entities.User{ID: uuid.New(), IsAdmin: true}
	stranger := &entities.User{ID: uuid.New()}
	owned := &entities.Carrier{ID: uuid.New(), OwnerID: &owner.ID}
	ownerless := &entities.Carrier{ID: uuid.New()}
	writeToken := &entities.ApiToken{HasWriteAccessTo: pq.StringArray{owned.ID.String()}}

	tests := []struct {
		name    string
		user    *entities.User
		token   *entities.ApiToken
		carrier *entities.Carrier
		want    bool
	}{
		// Signed in through the desktop app or the website: any carrier.
		{"owner", owner, nil, owned, true},
		{"stranger", stranger, nil, owned, true},
		{"stranger on ownerless carrier", stranger, nil, ownerless, true},
		{"admin", admin, nil, owned, true},
		// An API token keeps its own scope.
		{"api token of the owner", owner, &entities.ApiToken{}, owned, true},
		{"api token of an admin", admin, &entities.ApiToken{}, ownerless, true},
		{"api token with carrier access", stranger, writeToken, owned, true},
		{"api token without carrier access", stranger, writeToken, ownerless, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := connectorWriteAllowed(tt.user, tt.token, tt.carrier); got != tt.want {
				t.Fatalf("connectorWriteAllowed() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestCarrierRoutesLimitDesktopSessions(t *testing.T) {
	user := authtest.Setup(t)
	if err := auth.InitializeSessions(nil); err != nil {
		t.Fatal(err)
	}

	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "https://api.example/v1/auth/passivelogin", nil)
	ctx.Request.Header.Set("User-Agent", "RuehrstaatDesktop/test")
	pair, err := auth.CreateDesktopSessionForUser(ctx, user, "PC")
	if err != nil {
		t.Fatalf("CreateDesktopSessionForUser() error = %v", err)
	}

	router := gin.New()
	RegisterRoutes(router.Group("/v1"))

	tests := []struct {
		method string
		path   string
		body   string
		want   int
	}{
		// Reads are allowed (this one needs no database).
		{http.MethodGet, "/v1/carrier/service", "", http.StatusOK},
		// Anything that edits carriers outside the connector is refused before the handler.
		{http.MethodPost, "/v1/carrier/", `{}`, http.StatusForbidden},
		{http.MethodPatch, "/v1/carrier/" + uuid.NewString(), `{}`, http.StatusForbidden},
		{http.MethodPut, "/v1/carrier/" + uuid.NewString(), `{}`, http.StatusForbidden},
		// The connector is reached: an invalid body fails validation, not authorization.
		{http.MethodPut, "/v1/carrier/connector/jump", `{}`, http.StatusBadRequest},
		{http.MethodPut, "/v1/carrier/connector/seen", `{}`, http.StatusBadRequest},
		{http.MethodPut, "/v1/carrier/connector/market", `{"marketId":"1","timestamp":"2026-12-07T17:02:23Z"}`, http.StatusBadRequest},
		{http.MethodPut, "/v1/carrier/connector/market", `{"marketId":"1","timestamp":"2026-12-07T17:02:23Z","items":[{"commodity":"steel","stock":-1}]}`, http.StatusBadRequest},
		{http.MethodPut, "/v1/carrier/connector/trade", `{"marketId":"1","timestamp":"2026-12-07T17:02:23Z","commodity":"steel","kind":"steal","count":1}`, http.StatusBadRequest},
		{http.MethodPut, "/v1/carrier/connector/trade", `{"marketId":"1","timestamp":"2026-12-07T17:02:23Z","commodity":"steel","kind":"buy","count":0}`, http.StatusBadRequest},
		{http.MethodPut, "/v1/carrier/connector/seen", `{"marketId":"1","timestamp":"2026-12-07T17:02:07Z","system":"Sowiio","services":["dock",` + strings.Repeat(`"x",`, 100) + `"y"]}`, http.StatusBadRequest},
	}

	for _, tt := range tests {
		t.Run(tt.method+" "+tt.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(tt.method, "https://api.example"+tt.path, strings.NewReader(tt.body))
			req.Header.Set("User-Agent", "RuehrstaatDesktop/test")
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+pair.IdenityToken)
			router.ServeHTTP(w, req)
			if w.Code != tt.want {
				t.Fatalf("status = %d, want %d (body %s)", w.Code, tt.want, w.Body.String())
			}
		})
	}

	// From a browser context the same bearer gets nothing.
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "https://api.example/v1/carrier/service", nil)
	req.Header.Set("Origin", "https://app.example")
	req.Header.Set("Authorization", "Bearer "+pair.IdenityToken)
	router.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("browser-context status = %d, want %d", w.Code, http.StatusUnauthorized)
	}
}
