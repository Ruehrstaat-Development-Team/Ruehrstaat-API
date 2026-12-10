package logistics

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	carrierapi "ruehrstaat-backend/api/carrier"
	"ruehrstaat-backend/auth"
	"ruehrstaat-backend/auth/authtest"
	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/services/logistics"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// world is a squadron with a member who owns a carrier, a second member who hauls, and a
// signed-in commander outside the squadron.
type world struct {
	t       *testing.T
	router  *gin.Engine
	owner   session
	hauler  session
	outside session
	carrier uuid.UUID
}

type session struct {
	user    *entities.User
	web     string // identity token of a browser session
	refresh string // its refresh cookie
	desktop string // identity token of a desktop session
}

func newWorld(t *testing.T) *world {
	owner := authtest.Setup(t)
	if err := auth.InitializeSessions(nil); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		"ALTER TABLE users ADD COLUMN is_editor BOOLEAN NOT NULL DEFAULT false",
		"ALTER TABLE users ADD COLUMN squadron_rank TEXT NOT NULL DEFAULT 'none'",
		"ALTER TABLE users ADD COLUMN is_squadron_member BOOLEAN NOT NULL DEFAULT false",
		`CREATE TABLE carriers (
			id TEXT PRIMARY KEY, created_at DATETIME, updated_at DATETIME, deleted_at DATETIME,
			market_id TEXT NOT NULL, name TEXT NOT NULL, callsign TEXT NOT NULL,
			current_location TEXT NOT NULL, location_history TEXT NOT NULL DEFAULT '{}', location_since DATETIME,
			service_names TEXT NOT NULL DEFAULT '{}', services_since DATETIME,
			market_orders TEXT, market_since DATETIME, market_updated DATETIME, cargo_since DATETIME, cargo_counted_at DATETIME,
			docking_access TEXT NOT NULL DEFAULT 'all', allow_notorious BOOLEAN NOT NULL DEFAULT false,
			fuel_level INTEGER NOT NULL DEFAULT 0, cargo_space INTEGER NOT NULL DEFAULT 0, cargo_used INTEGER NOT NULL DEFAULT 0,
			cargo_change INTEGER NOT NULL DEFAULT 0, services_space INTEGER, ship_packs_space INTEGER, module_packs_space INTEGER, cargo_reserved INTEGER,
			balance INTEGER NOT NULL DEFAULT 0, reserve_balance INTEGER NOT NULL DEFAULT 0, available_balance INTEGER NOT NULL DEFAULT 0,
			owner_id TEXT, category TEXT NOT NULL DEFAULT 'other')`,
	} {
		if err := db.DB.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.DB.AutoMigrate(&entities.ConstructionSite{}, &entities.LogisticsOperation{}, &entities.OperationTarget{},
		&entities.OperationParticipant{}, &entities.OperationCarrier{}, &entities.CarrierCargo{}, &entities.CommanderCargo{}, &entities.LogisticsSale{},
		&entities.CommunityGoal{}, &entities.CommunityGoalPlayer{},
		&entities.CarrierRoute{}, &entities.CarrierRouteStop{}, &entities.CarrierRouteNotice{}, &entities.CarrierJumpSample{}); err != nil {
		t.Fatal(err)
	}

	hauler := &entities.User{ID: uuid.New(), CmdrName: "Hauler"}
	outside := &entities.User{ID: uuid.New(), CmdrName: "Stranger"}
	for _, u := range []*entities.User{hauler, outside} {
		if err := db.DB.Exec("INSERT INTO users (id, cmdr_name, is_activated, is_banned) VALUES (?, ?, true, false)", u.ID, u.CmdrName).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.DB.Exec("UPDATE users SET is_squadron_member = true, squadron_rank = 'brei' WHERE id IN (?, ?)", owner.ID, hauler.ID).Error; err != nil {
		t.Fatal(err)
	}
	carrier := uuid.New()
	if err := db.DB.Exec(`INSERT INTO carriers (id, market_id, name, callsign, current_location, owner_id) VALUES (?, '3706017536', 'RST Vanguard', 'J9L-T5W', 'Sowiio', ?)`, carrier, owner.ID).Error; err != nil {
		t.Fatal(err)
	}

	router := gin.New()
	group := router.Group("/v1")
	RegisterRoutes(group)
	carrierapi.RegisterRoutes(group)
	return &world{t: t, router: router, owner: signIn(t, owner), hauler: signIn(t, hauler), outside: signIn(t, outside), carrier: carrier}
}

func signIn(t *testing.T, user *entities.User) session {
	t.Helper()
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "https://api.example/v1/auth/login", nil)
	ctx.Request.Header.Set("User-Agent", "Mozilla/5.0")
	ctx.Request.Header.Set("Origin", "https://app.example")
	web, err := auth.CreateTokenPairForUser(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	ctx.Request = httptest.NewRequest(http.MethodPost, "https://api.example/v1/auth/passivelogin", nil)
	ctx.Request.Header.Set("User-Agent", "RuehrstaatDesktop/test")
	desktop, err := auth.CreateDesktopSessionForUser(ctx, user, "PC")
	if err != nil {
		t.Fatal(err)
	}
	return session{user: user, web: web.IdenityToken, refresh: web.RefreshToken, desktop: desktop.IdenityToken}
}

// web sends a request from the website.
func (w *world) web(s session, method, path, body string) (int, map[string]any) {
	w.t.Helper()
	req := httptest.NewRequest(method, "https://api.example/v1"+path, strings.NewReader(body))
	req.Header.Set("User-Agent", "Mozilla/5.0")
	req.Header.Set("Origin", "https://app.example")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.web)
	req.AddCookie(&http.Cookie{Name: "refresh_token", Value: s.refresh})
	return w.send(req)
}

// app sends a request from the desktop app.
func (w *world) app(s session, path, body string) (int, map[string]any) {
	w.t.Helper()
	req := httptest.NewRequest(http.MethodPut, "https://api.example/v1"+path, strings.NewReader(body))
	req.Header.Set("User-Agent", "RuehrstaatDesktop/test")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.desktop)
	return w.send(req)
}

// appAs sends a request from the desktop app reading the journal of this commander.
func (w *world) appAs(s session, commander, path, body string) (int, map[string]any) {
	w.t.Helper()
	req := httptest.NewRequest(http.MethodPut, "https://api.example/v1"+path, strings.NewReader(body))
	req.Header.Set("User-Agent", "RuehrstaatDesktop/test")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.desktop)
	req.Header.Set("X-RST-Commander", url.PathEscape(commander))
	return w.send(req)
}

func (w *world) send(req *http.Request) (int, map[string]any) {
	rec := httptest.NewRecorder()
	w.router.ServeHTTP(rec, req)
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if body == nil {
		body = map[string]any{"raw": rec.Body.String()}
	}
	return rec.Code, body
}

func (w *world) ok(code int, body map[string]any) map[string]any {
	w.t.Helper()
	if code < 200 || code > 299 {
		w.t.Fatalf("status %d: %v", code, body)
	}
	return body
}

// From the commander's journal at Linnaeus Legacy on 2026-12-07 (three of 16 resources).
const depot = `{"marketId":"3960461314","timestamp":"2026-12-07T16:52:07Z","name":"Orbital Construction Site: Linnaeus Legacy","system":"HIP 34138","stationType":"SpaceConstructionDepot","progress":0.206666,
	"resources":[{"commodity":"aluminium","required":1033,"provided":0,"payment":3239},{"commodity":"steel","required":2437,"provided":1232,"payment":5057},{"commodity":"titanium","required":1755,"provided":157,"payment":5360}]}`

func target(t *testing.T, op map[string]any, symbol string) map[string]any {
	t.Helper()
	for _, r := range op["targets"].([]any) {
		if r.(map[string]any)["commodity"] == symbol {
			return r.(map[string]any)
		}
	}
	t.Fatalf("no %s in %v", symbol, op["targets"])
	return nil
}

// numbers are a target's required, delivered, on carriers, in ships and to buy.
func numbers(r map[string]any) [5]float64 {
	return [5]float64{r["required"].(float64), r["delivered"].(float64), r["onCarriers"].(float64), r["inShips"].(float64), r["toBuy"].(float64)}
}

func TestColonisationOperationFromSiteToCompletion(t *testing.T) {
	w := newWorld(t)

	// Through the path apps from before the rename use.
	if body := w.ok(w.app(w.hauler, "/colonisation/connector/depot", depot)); body["site"] != "changed" {
		t.Fatalf("depot = %v", body)
	}
	if body := w.ok(w.app(w.hauler, "/logistics/connector/depot", strings.Replace(depot, "16:52:07", "16:40:00", 1))); body["site"] != "outdated" {
		t.Fatalf("older depot = %v", body)
	}
	if code, _ := w.web(w.outside, http.MethodGet, "/logistics/operations", ""); code != http.StatusForbidden {
		t.Fatalf("outsider sees projects: %d", code)
	}
	if code, _ := w.app(w.outside, "/logistics/connector/depot", depot); code != http.StatusOK {
		t.Fatalf("any commander may report sites: %d", code)
	}

	project := w.ok(w.web(w.owner, http.MethodPost, "/logistics/operations", `{"siteMarketId":"3960461314"}`))
	id := project["id"].(string)
	if project["name"] != "Linnaeus Legacy" || project["system"] != "HIP 34138" || project["type"] != "colonisation" || project["phase"] != "loading" ||
		project["joined"] != true || project["canEdit"] != true || project["canMovePhase"] != true {
		t.Fatalf("project = %v", project)
	}
	if got := numbers(target(t, project, "steel")); got != [5]float64{2437, 1232, 0, 0, 1205} {
		t.Fatalf("steel = %v", got)
	}

	// The owner counts the hold and adds the carrier; the hauler may not add it.
	carrier := w.carrier.String()
	w.ok(w.web(w.owner, http.MethodPut, "/carrier/"+carrier+"/cargo", `{"wholeHold":true,"items":[{"commodity":"steel","count":500}]}`))
	if code, _ := w.web(w.hauler, http.MethodPut, "/logistics/operations/"+id+"/carriers/"+carrier, ""); code != http.StatusForbidden {
		t.Fatalf("hauler added someone else's carrier: %d", code)
	}
	w.ok(w.web(w.owner, http.MethodPut, "/logistics/operations/"+id+"/carriers/"+carrier, ""))

	// Commanders trade and transfer at the carrier after the count.
	later := time.Now().UTC().Add(time.Minute).Format(time.RFC3339)
	earlier := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	if body := w.ok(w.app(w.hauler, "/carrier/connector/trade", `{"marketId":"3706017536","timestamp":"`+later+`","commodity":"steel","kind":"buy","count":100}`)); body["cargo"] != "changed" {
		t.Fatalf("trade = %v", body)
	}
	if body := w.ok(w.app(w.hauler, "/carrier/connector/trade", `{"marketId":"3706017536","timestamp":"`+earlier+`","commodity":"steel","kind":"buy","count":100}`)); body["cargo"] != "outdated" {
		t.Fatalf("trade before the count = %v", body)
	}
	if body := w.ok(w.app(w.owner, "/carrier/connector/transfer", `{"marketId":"3706017536","timestamp":"`+later+`","transfers":[{"commodity":"titanium","count":300,"direction":"tocarrier"}]}`)); body["cargo"] != "changed" {
		t.Fatalf("transfer = %v", body)
	}

	// The hauler joins; their ship's cargo counts.
	w.ok(w.web(w.hauler, http.MethodPut, "/logistics/operations/"+id+"/participants/me", ""))
	if body := w.ok(w.app(w.hauler, "/logistics/connector/cargo", `{"timestamp":"`+later+`","items":[{"commodity":"steel","count":100},{"commodity":"titanium","count":50}]}`)); body["cargo"] != "changed" {
		t.Fatalf("cargo = %v", body)
	}

	project = w.ok(w.web(w.hauler, http.MethodGet, "/logistics/operations/"+id, ""))
	if got := numbers(target(t, project, "steel")); got != [5]float64{2437, 1232, 400, 100, 705} {
		t.Fatalf("steel = %v", got)
	}
	if got := numbers(target(t, project, "titanium")); got != [5]float64{1755, 157, 300, 50, 1248} {
		t.Fatalf("titanium = %v", got)
	}
	if got := numbers(target(t, project, "aluminium")); got != [5]float64{1033, 0, 0, 0, 1033} {
		t.Fatalf("aluminium = %v", got)
	}
	if project["joined"] != true || project["canEdit"] != false || len(project["participants"].([]any)) != 2 {
		t.Fatalf("hauler's view = %v", project)
	}

	// The same account's commanders each fly a ship: a Cargo.json from one leaves the other's.
	for _, step := range []struct {
		count float64
		want  float64
	}{{30, 130}, {20, 120}} {
		body := fmt.Sprintf(`{"timestamp":"%s","items":[{"commodity":"steel","count":%v}]}`, later, step.count)
		w.ok(w.appAs(w.hauler, "Hauler", "/logistics/connector/cargo", body))
		project = w.ok(w.web(w.hauler, http.MethodGet, "/logistics/operations/"+id, ""))
		if got := numbers(target(t, project, "steel"))[3]; got != step.want {
			t.Fatalf("steel in ships after %v more on the second ship = %v, want %v", step.count, got, step.want)
		}
	}
	w.ok(w.appAs(w.hauler, "Hauler", "/logistics/connector/cargo", `{"timestamp":"`+later+`","items":[]}`))
	steel := target(t, project, "steel")
	if ships := steel["ships"].([]any); len(ships) != 1 || ships[0].(map[string]any)["name"] != "Hauler" {
		t.Fatalf("steel ships = %v", ships)
	}

	// A newer market listing more steel for sale raises the count; an older one doesn't.
	latest := time.Now().UTC().Add(2 * time.Minute).Format(time.RFC3339)
	w.ok(w.app(w.hauler, "/carrier/connector/market", `{"marketId":"3706017536","timestamp":"`+later+`","items":[{"commodity":"steel","buyPrice":4179,"stock":900}]}`))
	cargo := w.ok(w.web(w.hauler, http.MethodGet, "/carrier/"+carrier+"/cargo", ""))
	if items := cargo["items"].([]any); items[0].(map[string]any)["count"] != 400.0 || cargo["canCount"] != false {
		t.Fatalf("cargo after an old market = %v", cargo)
	}
	w.ok(w.app(w.hauler, "/carrier/connector/market", `{"marketId":"3706017536","timestamp":"`+latest+`","items":[{"commodity":"steel","buyPrice":4179,"stock":900}]}`))
	if got := numbers(target(t, w.ok(w.web(w.owner, http.MethodGet, "/logistics/operations/"+id, "")), "steel")); got[2] != 900 {
		t.Fatalf("steel after a newer market = %v", got)
	}

	// The site finishes: the operation is done.
	done := strings.Replace(strings.Replace(depot, "16:52:07", "18:00:00", 1), `"progress":0.206666`, `"progress":1,"complete":true`, 1)
	w.ok(w.app(w.hauler, "/logistics/connector/depot", done))
	list := w.listOperations(w.owner, "done")
	if len(list) != 1 || list[0]["phase"] != "done" || list[0]["status"] != "active" {
		t.Fatalf("done operations = %v", list)
	}
	if active := w.listOperations(w.owner, "active"); len(active) != 0 {
		t.Fatalf("active operations = %v", active)
	}
	history := w.ok(w.web(w.owner, http.MethodGet, "/logistics/operations/"+id, ""))["history"].([]any)
	if len(history) != 2 || history[1].(map[string]any)["phase"] != "done" || history[1].(map[string]any)["by"] != nil {
		t.Fatalf("history = %v", history)
	}
}

func (w *world) listOperations(s session, status string) []map[string]any {
	w.t.Helper()
	req := httptest.NewRequest(http.MethodGet, "https://api.example/v1/logistics/operations?status="+status, nil)
	req.Header.Set("User-Agent", "Mozilla/5.0")
	req.Header.Set("Origin", "https://app.example")
	req.Header.Set("Authorization", "Bearer "+s.web)
	req.AddCookie(&http.Cookie{Name: "refresh_token", Value: s.refresh})
	rec := httptest.NewRecorder()
	w.router.ServeHTTP(rec, req)
	var list []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		w.t.Fatalf("list: %d %s", rec.Code, rec.Body.String())
	}
	return list
}

func TestManualOperations(t *testing.T) {
	w := newWorld(t)
	if code, body := w.web(w.owner, http.MethodPost, "/logistics/operations", `{"name":"Next station","targets":[]}`); code != http.StatusBadRequest {
		t.Fatalf("project without requirements: %d %v", code, body)
	}
	if code, _ := w.web(w.owner, http.MethodPost, "/logistics/operations", `{"name":"X","targets":[{"commodity":"unobtainium","required":5}]}`); code != http.StatusBadRequest {
		t.Fatalf("unknown commodity: %d", code)
	}
	if code, _ := w.web(w.owner, http.MethodPost, "/logistics/operations", `{"name":"X","targets":[{"commodity":"steel","required":5},{"commodity":"$Steel_name;","required":6}]}`); code != http.StatusBadRequest {
		t.Fatalf("duplicate commodity: %d", code)
	}
	project := w.ok(w.web(w.owner, http.MethodPost, "/logistics/operations", `{"name":" Next station ","system":"HIP 34138","targets":[{"commodity":"Steel","required":2437,"provided":10},{"commodity":"liquidoxygen","required":780}]}`))
	id := project["id"].(string)
	if project["name"] != "Next station" || len(project["targets"].([]any)) != 2 || target(t, project, "liquidoxygen")["name"] != "Liquid oxygen" {
		t.Fatalf("project = %v", project)
	}
	if code, _ := w.web(w.hauler, http.MethodPatch, "/logistics/operations/"+id, `{"name":"Mine"}`); code != http.StatusForbidden {
		t.Fatalf("hauler renamed the project: %d", code)
	}
	project = w.ok(w.web(w.owner, http.MethodPatch, "/logistics/operations/"+id, `{"targets":[{"commodity":"steel","required":100}],"status":"archived"}`))
	if project["status"] != "archived" || len(project["targets"].([]any)) != 1 {
		t.Fatalf("updated = %v", project)
	}
	if code, _ := w.web(w.owner, http.MethodPatch, "/logistics/operations/"+id, `{"siteMarketId":"123"}`); code != http.StatusNotFound {
		t.Fatalf("link to an unseen site: %d", code)
	}
	if code, _ := w.web(w.owner, http.MethodDelete, "/logistics/operations/"+id, ""); code != http.StatusNoContent {
		t.Fatalf("delete: %d", code)
	}
	if code, _ := w.web(w.owner, http.MethodGet, "/logistics/operations/"+id, ""); code != http.StatusNotFound {
		t.Fatalf("deleted project: %d", code)
	}
}

func TestUploadsNotifyWatchingPages(t *testing.T) {
	w := newWorld(t)
	w.ok(w.app(w.hauler, "/logistics/connector/depot", depot))
	project := w.ok(w.web(w.owner, http.MethodPost, "/logistics/operations", `{"siteMarketId":"3960461314"}`))
	id := uuid.MustParse(project["id"].(string))
	w.ok(w.web(w.hauler, http.MethodPut, "/logistics/operations/"+id.String()+"/participants/me", ""))

	changed, stop := logistics.Subscribe(id)
	defer stop()
	expect := func(what string) {
		t.Helper()
		select {
		case <-changed:
		case <-time.After(time.Second):
			t.Fatalf("no notice after %s", what)
		}
	}
	w.ok(w.app(w.hauler, "/logistics/connector/cargo", `{"timestamp":"2026-12-07T17:00:00Z","items":[{"commodity":"steel","count":100}]}`))
	expect("a cargo upload")
	w.ok(w.app(w.hauler, "/logistics/connector/depot", strings.Replace(depot, `"provided":1232`, `"provided":1332`, 1)))
	expect("a site update")
	// Unchanged uploads don't notify.
	w.ok(w.app(w.hauler, "/logistics/connector/cargo", `{"timestamp":"2026-12-07T17:00:05Z","items":[{"commodity":"steel","count":100}]}`))
	select {
	case <-changed:
		t.Fatal("notice for an unchanged upload")
	case <-time.After(50 * time.Millisecond):
	}
}

func mustUUID(t *testing.T, s string) uuid.UUID {
	t.Helper()
	id, err := uuid.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return id
}
