package carrier

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"ruehrstaat-backend/auth"
	"ruehrstaat-backend/auth/authtest"
	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/util"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
)

// connectorTest signs a desktop app in for another user's carrier and sends connector writes
// through the real handlers and database.
type connectorTest struct {
	t      *testing.T
	router *gin.Engine
	bearer string
	id     uuid.UUID
	user   *entities.User
	// The same user signed in on the website.
	web, refresh string
}

func newConnectorTest(t *testing.T) *connectorTest {
	user := authtest.Setup(t)
	if err := auth.InitializeSessions(nil); err != nil {
		t.Fatal(err)
	}
	if err := db.DB.Exec(`CREATE TABLE carriers (
		id TEXT PRIMARY KEY, created_at DATETIME, updated_at DATETIME, deleted_at DATETIME,
		market_id TEXT NOT NULL, name TEXT NOT NULL, callsign TEXT NOT NULL,
		current_location TEXT NOT NULL, location_history TEXT NOT NULL DEFAULT '{}', location_since DATETIME,
		service_names TEXT NOT NULL DEFAULT '{}', services_since DATETIME,
		market_orders TEXT, market_since DATETIME, market_updated DATETIME, cargo_since DATETIME,
		services_space INTEGER, ship_packs_space INTEGER, module_packs_space INTEGER, cargo_reserved INTEGER, cargo_change INTEGER NOT NULL DEFAULT 0, cargo_counted_at DATETIME,
		docking_access TEXT NOT NULL DEFAULT 'all', allow_notorious BOOLEAN NOT NULL DEFAULT false,
		fuel_level INTEGER NOT NULL DEFAULT 0, fuel_since DATETIME, tritium_reserve BOOLEAN NOT NULL DEFAULT false, finance_since DATETIME, cargo_space INTEGER NOT NULL DEFAULT 0, cargo_used INTEGER NOT NULL DEFAULT 0,
		balance INTEGER NOT NULL DEFAULT 0, reserve_balance INTEGER NOT NULL DEFAULT 0, available_balance INTEGER NOT NULL DEFAULT 0,
		owner_id TEXT, category TEXT NOT NULL DEFAULT 'other')`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.DB.AutoMigrate(&entities.ConstructionSite{}, &entities.LogisticsOperation{}, &entities.OperationTarget{},
		&entities.OperationParticipant{}, &entities.OperationCarrier{}, &entities.CarrierCargo{}, &entities.CommanderCargo{},
		&entities.CarrierRoute{}, &entities.CarrierRouteStop{}, &entities.CarrierRouteNotice{}, &entities.CarrierJumpSample{}); err != nil {
		t.Fatal(err)
	}
	// Owned by someone else: the desktop user may still report what they see.
	id := uuid.New()
	owner := uuid.New()
	if err := db.DB.Exec(`INSERT INTO carriers (id, market_id, name, callsign, current_location, service_names, docking_access, owner_id, fuel_level)
		VALUES (?, '3706017536', 'RST Vanguard', 'J9L-T5W', 'Sol', '{Commodities,Shipyard}', 'squadronfriends', ?, 697)`, id, owner).Error; err != nil {
		t.Fatal(err)
	}

	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "https://api.example/v1/auth/passivelogin", nil)
	ctx.Request.Header.Set("User-Agent", "RuehrstaatDesktop/test")
	pair, err := auth.CreateDesktopSessionForUser(ctx, user, "PC")
	if err != nil {
		t.Fatal(err)
	}
	ctx.Request = httptest.NewRequest(http.MethodPost, "https://api.example/v1/auth/login", nil)
	ctx.Request.Header.Set("User-Agent", "Mozilla/5.0")
	ctx.Request.Header.Set("Origin", "https://app.example")
	web, err := auth.CreateTokenPairForUser(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	RegisterRoutes(router.Group("/v1"))
	return &connectorTest{t: t, router: router, bearer: pair.IdenityToken, id: id, user: user, web: web.IdenityToken, refresh: web.RefreshToken}
}

func (ct *connectorTest) put(path, body string) map[string]any {
	ct.t.Helper()
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "https://api.example/v1/carrier/connector/"+path, strings.NewReader(body))
	req.Header.Set("User-Agent", "RuehrstaatDesktop/test")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+ct.bearer)
	ct.router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		ct.t.Fatalf("PUT %s = %d %s", path, w.Code, w.Body.String())
	}
	var result map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &result)
	return result
}

// status sends a connector write and returns only the status code.
func (ct *connectorTest) status(path, body string) int {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "https://api.example/v1/carrier/connector/"+path, strings.NewReader(body))
	req.Header.Set("User-Agent", "RuehrstaatDesktop/test")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+ct.bearer)
	ct.router.ServeHTTP(w, req)
	return w.Code
}

// request sends an API call from the website, signed in as the same user, and wants 200.
func (ct *connectorTest) request(method, path, body string) map[string]any {
	ct.t.Helper()
	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, "https://api.example"+path, strings.NewReader(body))
	req.Header.Set("User-Agent", "Mozilla/5.0")
	req.Header.Set("Origin", "https://app.example")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+ct.web)
	req.AddCookie(&http.Cookie{Name: "refresh_token", Value: ct.refresh})
	ct.router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		ct.t.Fatalf("%s %s = %d %s", method, path, w.Code, w.Body.String())
	}
	var result map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &result)
	return result
}

func (ct *connectorTest) exec(sql string) {
	ct.t.Helper()
	if err := db.DB.Exec(sql).Error; err != nil {
		ct.t.Fatal(err)
	}
}

func (ct *connectorTest) load() *entities.Carrier {
	ct.t.Helper()
	cr := &entities.Carrier{}
	if err := db.DB.Where("id = ?", ct.id).First(cr).Error; err != nil {
		ct.t.Fatal(err)
	}
	return cr
}

func TestConnectorWritesKeepEachOthersFields(t *testing.T) {
	ct := newConnectorTest(t)

	market := ct.put("market", `{"marketId":"3706017536","timestamp":"2026-12-07T17:02:23Z","items":[
		{"commodity":"Steel","name":"Steel","category":"Metals","buyPrice":4179,"stock":1144},
		{"commodity":"water","name":"Water","category":"Chemicals","buyPrice":260},
		{"commodity":"tritium","name":"Tritium","category":"Chemicals","sellPrice":51294,"demand":1000}]}`)
	if market["market"] != outcomeChanged {
		t.Fatalf("market = %v", market)
	}
	if trade := ct.put("trade", `{"marketId":"3706017536","timestamp":"2026-12-07T17:05:00Z","commodity":"steel","kind":"buy","count":720}`); trade["market"] != outcomeChanged {
		t.Fatalf("trade = %v", trade)
	}
	if trade := ct.put("trade", `{"marketId":"3706017536","timestamp":"2026-12-07T17:01:00Z","commodity":"steel","kind":"buy","count":1}`); trade["market"] != outcomeOutdated {
		t.Fatalf("trade before the market was seen = %v", trade)
	}
	seen := ct.put("seen", `{"marketId":"3706017536","timestamp":"2026-12-07T17:06:00Z","system":"Sowiio","services":["dock","commodities","refuel"]}`)
	if seen["location"] != outcomeChanged || seen["services"] != outcomeChanged {
		t.Fatalf("seen = %v", seen)
	}
	if access := ct.put("access", `{"marketId":"3706017536","access":"friends","allowNotorious":true}`); access["success"] != true {
		t.Fatalf("access = %v", access)
	}

	cr := ct.load()
	if cr.CurrentLocation != "Sowiio" || !slices.Equal([]string(cr.LocationHistory), []string{"Sol"}) || !cr.LocationSince.Equal(at("17:06:00")) {
		t.Fatalf("location = %q %q %v", cr.CurrentLocation, cr.LocationHistory, cr.LocationSince)
	}
	if !slices.Equal([]string(cr.ServiceNames), []string{"Commodities", "Refuel"}) {
		t.Fatalf("services = %q", cr.ServiceNames)
	}
	if cr.DockingAccess != entities.DockingAccessFriends || !cr.AllowNotorious {
		t.Fatalf("access = %q %v", cr.DockingAccess, cr.AllowNotorious)
	}
	want := entities.CarrierMarketOrders{
		{Commodity: "steel", Name: "Steel", Category: "Metals", BuyPrice: 4179, Stock: 424},
		{Commodity: "water", Name: "Water", Category: "Chemicals", BuyPrice: 260},
		{Commodity: "tritium", Name: "Tritium", Category: "Chemicals", SellPrice: 51294, Demand: 1000},
	}
	if !slices.Equal(cr.MarketOrders, want) {
		t.Fatalf("market = %+v", cr.MarketOrders)
	}
	if !cr.MarketSince.Equal(at("17:02:23")) || !cr.MarketUpdated.Equal(at("17:05:00")) {
		t.Fatalf("market times = %v %v", cr.MarketSince, cr.MarketUpdated)
	}
	// Columns the connector doesn't own are untouched.
	if cr.Name != "RST Vanguard" || cr.FuelLevel != 697 || cr.OwnerID == nil || cr.UpdatedAt.IsZero() {
		t.Fatalf("carrier = %+v", cr)
	}
}

func TestConnectorAnswersUnknownCarriers(t *testing.T) {
	ct := newConnectorTest(t)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "https://api.example/v1/carrier/connector/seen", strings.NewReader(`{"marketId":"3700821248","timestamp":"2026-12-07T17:02:07Z","system":"Sowiio"}`))
	req.Header.Set("User-Agent", "RuehrstaatDesktop/test")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+ct.bearer)
	ct.router.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), `"C2001"`) {
		t.Fatalf("unknown carrier = %d %s", w.Code, w.Body.String())
	}
}

func TestCarrierOverrideKeepsOwnerForNonAdmins(t *testing.T) {
	ct := newConnectorTest(t)
	ct.exec("UPDATE carriers SET owner_id = '" + ct.user.ID.String() + "'")

	for name, owner := range map[string]string{
		"clear":    "",
		"reassign": `"ownerId":"` + uuid.NewString() + `",`,
	} {
		t.Run(name, func(t *testing.T) {
			ct.request(http.MethodPut, "/v1/carrier/"+ct.id.String(), `{`+owner+`"marketId":"3706017536","name":"RST Vanguard","callsign":"J9L-T5W",
				"currentLocation":"Sol","dockingAccess":"all","category":"other"}`)
			if cr := ct.load(); cr.OwnerID == nil || *cr.OwnerID != ct.user.ID {
				t.Fatalf("owner = %v, want %v", cr.OwnerID, ct.user.ID)
			}
		})
	}
}

// API tokens issued before token_sha512 are checked against bcrypt once and found by their
// SHA-512 from then on; dead tokens get one 401 body.
func TestAPITokenAuthentication(t *testing.T) {
	ct := newConnectorTest(t)
	ct.exec(`CREATE TABLE api_tokens (id TEXT PRIMARY KEY, user_id TEXT NOT NULL, is_revoked BOOLEAN NOT NULL DEFAULT false,
		expires_at DATETIME NOT NULL, prefix TEXT NOT NULL DEFAULT '', token TEXT NOT NULL DEFAULT '', token_sha512 TEXT,
		has_full_read_access BOOLEAN NOT NULL DEFAULT false, has_full_write_access BOOLEAN NOT NULL DEFAULT false,
		has_read_access_to TEXT NOT NULL DEFAULT '{}', has_write_access_to TEXT NOT NULL DEFAULT '{}')`)
	insert := func(raw string, revoked bool, expiresAt time.Time) uuid.UUID {
		hash, err := bcrypt.GenerateFromPassword([]byte(raw), bcrypt.MinCost)
		if err != nil {
			t.Fatal(err)
		}
		id := uuid.New()
		if err := db.DB.Exec("INSERT INTO api_tokens (id, user_id, is_revoked, expires_at, prefix, token, has_full_read_access) VALUES (?, ?, ?, ?, ?, ?, true)",
			id, ct.user.ID, revoked, expiresAt, raw[:8], string(hash)).Error; err != nil {
			t.Fatal(err)
		}
		return id
	}
	get := func(raw string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "https://api.example/v1/carrier/"+ct.id.String(), nil)
		req.Header.Set("X-RST-User-Id", ct.user.ID.String())
		req.Header.Set("X-RST-Token", raw)
		ct.router.ServeHTTP(w, req)
		return w
	}
	sha512Of := func(id uuid.UUID) *string {
		token := &entities.ApiToken{}
		if err := db.DB.Where("id = ?", id).First(token).Error; err != nil {
			t.Fatal(err)
		}
		return token.TokenSHA512
	}

	live := strings.Repeat("a", 64)
	liveID := insert(live, false, time.Now().Add(time.Hour))
	if w := get(live[:8] + strings.Repeat("b", 56)); w.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token with the same prefix = %d", w.Code)
	}
	if got := sha512Of(liveID); got != nil {
		t.Fatalf("token_sha512 after a wrong token = %q", *got)
	}
	if w := get(live); w.Code != http.StatusOK {
		t.Fatalf("legacy token = %d %s", w.Code, w.Body.String())
	}
	if got := sha512Of(liveID); got == nil || *got != util.HashToken(live) {
		t.Fatalf("token_sha512 after the bcrypt check = %v", got)
	}
	// From now on the bcrypt hash plays no part.
	ct.exec("UPDATE api_tokens SET token = '' WHERE id = '" + liveID.String() + "'")
	if w := get(live); w.Code != http.StatusOK {
		t.Fatalf("token by its sha512 = %d %s", w.Code, w.Body.String())
	}

	for name, raw := range map[string]string{"revoked": strings.Repeat("c", 64), "expired": strings.Repeat("d", 64)} {
		insert(raw, name == "revoked", time.Now().Add(map[string]time.Duration{"revoked": time.Hour, "expired": -time.Hour}[name]))
		for range 2 { // by bcrypt, then by its sha512
			w := get(raw)
			var body map[string]any
			if w.Code != http.StatusUnauthorized || json.Unmarshal(w.Body.Bytes(), &body) != nil {
				t.Fatalf("%s token = %d %s, want one 401 body", name, w.Code, w.Body.String())
			}
		}
	}
}

// An API token reads the cargo ledger only of carriers it may read, as on GET /carrier/:id.
func TestCargoLedgerFollowsAPITokenReadAccess(t *testing.T) {
	ct := newConnectorTest(t)
	ct.exec("ALTER TABLE users ADD COLUMN is_squadron_member BOOLEAN NOT NULL DEFAULT false")
	ct.exec("UPDATE users SET is_squadron_member = true WHERE id = '" + ct.user.ID.String() + "'")
	ct.exec(`CREATE TABLE api_tokens (id TEXT PRIMARY KEY, user_id TEXT NOT NULL, is_revoked BOOLEAN NOT NULL DEFAULT false,
		expires_at DATETIME NOT NULL, prefix TEXT NOT NULL DEFAULT '', token TEXT NOT NULL DEFAULT '', token_sha512 TEXT,
		has_full_read_access BOOLEAN NOT NULL DEFAULT false, has_full_write_access BOOLEAN NOT NULL DEFAULT false,
		has_read_access_to TEXT NOT NULL DEFAULT '{}', has_write_access_to TEXT NOT NULL DEFAULT '{}')`)
	cargo := func(readAccessTo string) int {
		raw := uuid.NewString()[:8] + strings.Repeat("e", 56)
		if err := db.DB.Exec("INSERT INTO api_tokens (id, user_id, expires_at, prefix, token_sha512, has_read_access_to) VALUES (?, ?, ?, ?, ?, ?)",
			uuid.New(), ct.user.ID, time.Now().Add(time.Hour), raw[:8], util.HashToken(raw), readAccessTo).Error; err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "https://api.example/v1/carrier/"+ct.id.String()+"/cargo", nil)
		req.Header.Set("X-RST-User-Id", ct.user.ID.String())
		req.Header.Set("X-RST-Token", raw)
		ct.router.ServeHTTP(w, req)
		return w.Code
	}

	// The carrier belongs to someone else and the token was not granted it.
	if code := cargo("{}"); code != http.StatusForbidden {
		t.Fatalf("cargo of a carrier the token may not read = %d, want 403", code)
	}
	if code := cargo("{" + ct.id.String() + "}"); code == http.StatusForbidden || code == http.StatusUnauthorized {
		t.Fatalf("cargo of a carrier the token may read = %d", code)
	}
}
