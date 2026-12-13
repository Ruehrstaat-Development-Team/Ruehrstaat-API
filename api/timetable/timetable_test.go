package timetable

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	carrierapi "ruehrstaat-backend/api/carrier"
	"ruehrstaat-backend/api/live"
	"ruehrstaat-backend/auth"
	"ruehrstaat-backend/auth/authtest"
	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"
	services "ruehrstaat-backend/services/live"
	"ruehrstaat-backend/services/timetable"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// world has a carrier owner, another member, an admin and visitors, and the owner's carrier
// at the start of the test route.
type world struct {
	t       *testing.T
	router  *gin.Engine
	owner   session
	member  session
	admin   session
	carrier uuid.UUID
	route   []byte
}

type session struct {
	user    *entities.User
	web     string
	refresh string
	desktop string
}

// The test route, cut from a real spansh export: Sowiio → Wregoe NV-T b46-0 → Wregoe ZR-I
// d10-6 → Plaa Trua HS-S c17-0 → HD 102897 (restock 826 t) → HIP 58832.
const (
	addrWregoeNV = "673103291793"
	addrHD102897 = "10645784899"
	addrHIP58832 = "10461677819"
)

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
	if err := db.DB.AutoMigrate(&entities.LogisticsOperation{}, &entities.OperationCarrier{}, &entities.OperationParticipant{}, &entities.CarrierCargo{},
		&entities.CarrierRoute{}, &entities.CarrierRouteStop{}, &entities.CarrierRouteNotice{}, &entities.CarrierJumpSample{}); err != nil {
		t.Fatal(err)
	}
	member := &entities.User{ID: uuid.New(), CmdrName: "Hauler"}
	admin := &entities.User{ID: uuid.New(), CmdrName: "Admiral", IsAdmin: true}
	for _, u := range []*entities.User{member, admin} {
		if err := db.DB.Exec("INSERT INTO users (id, cmdr_name, is_activated, is_banned, is_admin) VALUES (?, ?, true, false, ?)", u.ID, u.CmdrName, u.IsAdmin).Error; err != nil {
			t.Fatal(err)
		}
	}
	carrier := uuid.New()
	if err := db.DB.Exec(`INSERT INTO carriers (id, market_id, name, callsign, current_location, owner_id) VALUES (?, '3706017536', 'RST Vanguard', 'J9L-T5W', 'Sowiio', ?)`, carrier, owner.ID).Error; err != nil {
		t.Fatal(err)
	}
	route, err := os.ReadFile("testdata/spansh_route.json")
	if err != nil {
		t.Fatal(err)
	}

	router := gin.New()
	group := router.Group("/v1")
	RegisterRoutes(group)
	carrierapi.RegisterRoutes(group)
	return &world{t: t, router: router, owner: signIn(t, owner), member: signIn(t, member), admin: signIn(t, admin), carrier: carrier, route: route}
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

func (w *world) public(path string) (int, map[string]any) {
	w.t.Helper()
	return w.send(httptest.NewRequest(http.MethodGet, "https://api.example/v1"+path, nil))
}

func (w *world) app(s session, path, body string) (int, map[string]any) {
	w.t.Helper()
	req := httptest.NewRequest(http.MethodPut, "https://api.example/v1"+path, strings.NewReader(body))
	req.Header.Set("User-Agent", "RuehrstaatDesktop/test")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.desktop)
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

func (w *world) fails(want int, code string, got int, body map[string]any) {
	w.t.Helper()
	if got != want || code != "" && body["code"] != code {
		w.t.Fatalf("status %d %v, want %d %s", got, body, want, code)
	}
}

// importRoute imports the test route for the owner's carrier.
func (w *world) importRoute(extra string) map[string]any {
	w.t.Helper()
	return w.ok(w.web(w.owner, http.MethodPost, "/timetables", fmt.Sprintf(`{"carrierId":"%s","spansh":%s%s}`, w.carrier, w.route, extra)))
}

func stop(view map[string]any, position int) map[string]any {
	return view["stops"].([]any)[position].(map[string]any)
}

func codeOf(rst *errors.RstError) string { return rst.Code() }

func rfc(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func noticeCodes(view map[string]any) []string {
	var codes []string
	for _, n := range view["notices"].([]any) {
		codes = append(codes, n.(map[string]any)["code"].(string))
	}
	return codes
}

func TestImportAndRead(t *testing.T) {
	w := newWorld(t)
	if board := w.ok(w.public("/public/timetables")); len(board["timetables"].([]any)) != 0 {
		t.Fatalf("empty board = %v", board)
	}
	code, body := w.web(w.member, http.MethodPost, "/timetables", fmt.Sprintf(`{"carrierId":"%s","spansh":%s}`, w.carrier, w.route))
	w.fails(http.StatusForbidden, codeOf(timetable.ErrNotOwner), code, body)

	view := w.importRoute("")
	id := view["id"].(string)
	if view["name"] != "Sowiio → HIP 58832" || view["jumps"] != 5.0 || view["canEdit"] != true || view["status"] != "active" || len(view["stops"].([]any)) != 6 {
		t.Fatalf("imported = %v", view)
	}
	if d := view["distance"].(float64); d < 2338 || d > 2339 {
		t.Fatalf("distance = %v", d)
	}
	hd := stop(view, 4)
	if hd["name"] != "HD 102897" || hd["systemAddress"] != addrHD102897 || hd["mustRestock"] != true || hd["restockAmount"] != 826.0 {
		t.Fatalf("restock stop for the owner = %v", hd)
	}
	if r := view["restock"].(map[string]any); r["stops"] != 1.0 || r["amount"] != 826.0 {
		t.Fatalf("restock = %v", r)
	}
	if stop(view, 3)["icyRing"] != true || stop(view, 5)["waypoint"] != false {
		t.Fatalf("flags: %v / %v", stop(view, 3), stop(view, 5))
	}

	// Visitors and other members see the timetable without the owner's notes.
	for name, get := range map[string]func() (int, map[string]any){
		"visitor": func() (int, map[string]any) { return w.public("/public/timetables/" + id) },
		"member":  func() (int, map[string]any) { return w.web(w.member, http.MethodGet, "/timetables/"+id, "") },
	} {
		v := w.ok(get())
		if _, has := stop(v, 4)["mustRestock"]; has || v["restock"] != nil || v["canEdit"] != false {
			t.Fatalf("%s sees the owner's notes: %v", name, v)
		}
	}
	if v := w.ok(w.web(w.admin, http.MethodGet, "/timetables/"+id, "")); v["canEdit"] != true || v["restock"] == nil {
		t.Fatalf("admin view = %v", v)
	}

	board := w.ok(w.public("/public/timetables"))["timetables"].([]any)
	if len(board) != 1 || board[0].(map[string]any)["state"] != "planned" || board[0].(map[string]any)["to"] != "HIP 58832" {
		t.Fatalf("board = %v", board)
	}

	// The export as text, with a name and departure: it replaces the active timetable.
	text, _ := json.Marshal(string(w.route))
	departs := time.Now().Add(time.Hour).Truncate(time.Second)
	second := w.ok(w.web(w.owner, http.MethodPost, "/timetables", fmt.Sprintf(`{"carrierId":"%s","spansh":%s,"name":"Into the black","departAt":"%s"}`, w.carrier, text, rfc(departs))))
	if second["name"] != "Into the black" || second["departAt"] != rfc(departs) {
		t.Fatalf("second = %v", second)
	}
	if first := w.ok(w.public("/public/timetables/" + id)); first["status"] != "replaced" {
		t.Fatalf("first after the second = %v", first["status"])
	}
	if board := w.ok(w.public("/public/timetables"))["timetables"].([]any); len(board) != 1 || board[0].(map[string]any)["id"] != second["id"] {
		t.Fatalf("board after replacing = %v", board)
	}
	if all := w.ok(w.public("/public/timetables?status=all&carrier=" + w.carrier.String()))["timetables"].([]any); len(all) != 2 {
		t.Fatalf("all of the carrier's = %v", all)
	}
	// The carriers the owner may import for, with the timetable each has active.
	req := httptest.NewRequest(http.MethodGet, "https://api.example/v1/timetables/carriers", nil)
	req.Header.Set("User-Agent", "Mozilla/5.0")
	req.Header.Set("Origin", "https://app.example")
	req.Header.Set("Authorization", "Bearer "+w.owner.web)
	req.AddCookie(&http.Cookie{Name: "refresh_token", Value: w.owner.refresh})
	rec := httptest.NewRecorder()
	w.router.ServeHTTP(rec, req)
	var choices []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &choices); err != nil || len(choices) != 1 || choices[0]["activeTimetable"] != second["id"] {
		t.Fatalf("carriers: %d %s", rec.Code, rec.Body.String())
	}
}

func TestImportErrors(t *testing.T) {
	w := newWorld(t)
	post := func(body string) (int, map[string]any) { return w.web(w.owner, http.MethodPost, "/timetables", body) }
	carrier := w.carrier.String()
	code, body := post(`{"carrierId":"` + carrier + `"}`)
	w.fails(http.StatusBadRequest, codeOf(timetable.ErrNoRouteOrLink), code, body)
	code, body = post(`{"carrierId":"` + carrier + `","spansh":{"hello":"world"}}`)
	w.fails(http.StatusBadRequest, codeOf(timetable.ErrInvalidRoute), code, body)
	code, body = post(`{"carrierId":"` + carrier + `","spansh":{"job":"x","status":"queued","state":"queued"}}`)
	w.fails(http.StatusBadRequest, codeOf(timetable.ErrRouteNotReady), code, body)
	code, body = post(`{"carrierId":"` + carrier + `","spanshUrl":"https://example.com/fleet-carrier/results/F79BDC2A-F4C3-11F1-9BF0-E0FDD3DBCFC4"}`)
	w.fails(http.StatusBadRequest, codeOf(timetable.ErrInvalidLink), code, body)
	code, body = post(`{"carrierId":"` + uuid.NewString() + `","spansh":{}}`)
	w.fails(http.StatusNotFound, codeOf(timetable.ErrCarrierNotFound), code, body)

	// A results link is fetched from spansh.
	defer func(f func(context.Context, string) ([]byte, *errors.RstError)) { timetable.FetchSpansh = f }(timetable.FetchSpansh)
	var asked string
	timetable.FetchSpansh = func(_ context.Context, job string) ([]byte, *errors.RstError) {
		asked = job
		return w.route, nil
	}
	view := w.ok(post(`{"carrierId":"` + carrier + `","spanshUrl":"https://spansh.co.uk/fleet-carrier/results/f79bdc2a-f4c3-11f1-9bf0-e0fdd3dbcfc4?foo=1"}`))
	if asked != "F79BDC2A-F4C3-11F1-9BF0-E0FDD3DBCFC4" || view["spanshJob"] != "F79BDC2A-F4C3-11F1-9BF0-E0FDD3DBCFC4" {
		t.Fatalf("asked spansh for %q, job %v", asked, view["spanshJob"])
	}
}

func TestPlotRoute(t *testing.T) {
	w := newWorld(t)
	defer func(plot func(context.Context, []string, int) (string, *errors.RstError), fetch func(context.Context, string) ([]byte, *errors.RstError), search func(context.Context, string) ([]string, *errors.RstError)) {
		timetable.PlotSpansh, timetable.FetchSpansh, timetable.SearchSystems = plot, fetch, search
	}(timetable.PlotSpansh, timetable.FetchSpansh, timetable.SearchSystems)

	const job = "F79BDC2A-F4C3-11F1-9BF0-E0FDD3DBCFC4"
	var asked []string
	var used, plots int
	var refusal, fetched *errors.RstError
	timetable.PlotSpansh = func(_ context.Context, systems []string, capacity int) (string, *errors.RstError) {
		plots++
		asked, used = systems, capacity
		return job, refusal
	}
	timetable.FetchSpansh = func(context.Context, string) ([]byte, *errors.RstError) { return w.route, fetched }
	plot := func(s session, systems string, capacity int) (int, map[string]any) {
		return w.web(s, http.MethodPost, "/timetables/plots", fmt.Sprintf(`{"carrierId":"%s","systems":%s,"capacityUsed":%d}`, w.carrier, systems, capacity))
	}
	const systems = `[" Sowiio","HIP 58832"]`

	// Only who may import a route may plot one.
	code, body := plot(w.member, systems, 0)
	w.fails(http.StatusForbidden, codeOf(timetable.ErrNotOwner), code, body)
	code, body = plot(w.owner, `["Sowiio"]`, 0)
	w.fails(http.StatusBadRequest, codeOf(timetable.ErrInvalidSystems), code, body)
	code, body = plot(w.owner, systems, 25001)
	w.fails(http.StatusBadRequest, codeOf(timetable.ErrInvalidCapacity), code, body)
	if plots != 0 {
		t.Fatalf("spansh was asked %d times for refused routes", plots)
	}

	// Plot, wait, read, import.
	if got := w.ok(plot(w.owner, systems, 12000)); got["job"] != job || strings.Join(asked, "|") != "Sowiio|HIP 58832" || used != 12000 {
		t.Fatalf("plot = %v, asked for %v with %d t", got, asked, used)
	}
	fetched = timetable.ErrRouteNotReady
	if got := w.ok(w.web(w.owner, http.MethodGet, "/timetables/plots/"+job, "")); got["ready"] != false {
		t.Fatalf("while plotting = %v", got)
	}
	fetched = nil
	got := w.ok(w.web(w.owner, http.MethodGet, "/timetables/plots/"+job, ""))
	if got["ready"] != true || got["jumps"] != 5.0 || fmt.Sprint(got["systems"]) != "[Sowiio HIP 58832]" || got["tritiumUsed"].(float64) <= 0 {
		t.Fatalf("plotted = %v", got)
	}
	view := w.ok(w.web(w.owner, http.MethodPost, "/timetables", fmt.Sprintf(`{"carrierId":"%s","spanshUrl":"%s"}`, w.carrier, job)))
	if view["jumps"] != 5.0 || view["spanshJob"] != job {
		t.Fatalf("imported = %v", view)
	}

	// Spansh's refusals reach the user.
	refusal = timetable.ErrUnknownStart
	code, body = plot(w.owner, systems, 0)
	w.fails(http.StatusBadRequest, codeOf(timetable.ErrUnknownStart), code, body)
	fetched = timetable.ErrNoRoute
	code, body = w.web(w.owner, http.MethodGet, "/timetables/plots/"+job, "")
	w.fails(http.StatusBadRequest, codeOf(timetable.ErrNoRoute), code, body)
	code, body = w.web(w.owner, http.MethodGet, "/timetables/plots/nonsense", "")
	w.fails(http.StatusBadRequest, codeOf(timetable.ErrInvalidLink), code, body)
	if code, _ = w.public("/timetables/plots/" + job); code != http.StatusUnauthorized {
		t.Fatalf("a visitor gets %d", code)
	}

	// The system a carrier parked at a planet is in, without asking spansh; suggestions ask it.
	timetable.SearchSystems = func(_ context.Context, text string) ([]string, *errors.RstError) {
		return []string{text + " 1"}, nil
	}
	if _, body := w.web(w.owner, http.MethodGet, "/timetables/systems?at=ICZ+CB-W+b2-7+5+a", ""); body["raw"] != `["ICZ CB-W b2-7"]` {
		t.Fatalf("at = %v", body)
	}
	if _, body := w.web(w.owner, http.MethodGet, "/timetables/systems?q=HIP", ""); body["raw"] != `["HIP 1"]` {
		t.Fatalf("suggestions = %v", body)
	}
	if _, body := w.web(w.owner, http.MethodGet, "/timetables/systems?q=H", ""); body["raw"] != `[]` {
		t.Fatalf("suggestions for one letter = %v", body)
	}

	// Two plots reached spansh so far; the hour allows 30.
	refusal = nil
	for range 28 {
		w.ok(plot(w.owner, systems, 0))
	}
	code, body = plot(w.owner, systems, 0)
	w.fails(http.StatusTooManyRequests, codeOf(timetable.ErrTooManyPlots), code, body)
	w.ok(plot(w.admin, systems, 0))
}

func TestPlanLayovers(t *testing.T) {
	w := newWorld(t)
	view := w.importRoute("")
	id := view["id"].(string)
	departs := time.Now().Add(time.Hour).Truncate(time.Second)
	view = w.ok(w.web(w.owner, http.MethodPatch, "/timetables/"+id, `{"departAt":"`+rfc(departs)+`"}`))
	planned := stop(view, 1)["planned"].(map[string]any)
	if planned["arrival"] != rfc(departs) || planned["departure"] != rfc(departs.Add(20*time.Minute)) {
		t.Fatalf("planned stop 1 = %v", planned)
	}

	code, body := w.web(w.owner, http.MethodPatch, "/timetables/"+id+"/stops/0", `{"layover":true}`)
	w.fails(http.StatusBadRequest, codeOf(timetable.ErrInvalidStop), code, body)
	code, body = w.web(w.owner, http.MethodPatch, "/timetables/"+id+"/stops/5", `{"layover":true}`)
	w.fails(http.StatusBadRequest, codeOf(timetable.ErrInvalidStop), code, body)
	code, body = w.web(w.member, http.MethodPatch, "/timetables/"+id+"/stops/2", `{"layover":true}`)
	w.fails(http.StatusForbidden, codeOf(timetable.ErrNotOwner), code, body)

	// A layover without a time: the rest of the route counts from when it goes on.
	view = w.ok(w.web(w.owner, http.MethodPatch, "/timetables/"+id+"/stops/2", `{"layover":true,"note":"Sleep"}`))
	if s := stop(view, 3)["planned"].(map[string]any); s["arrival"] != nil || s["anchor"] != 2.0 || s["arrivalOffset"] != 0.0 {
		t.Fatalf("after an open layover = %v", s)
	}
	board := w.ok(w.public("/public/timetables"))["timetables"].([]any)[0].(map[string]any)
	if lay := board["nextLayover"].(map[string]any); lay["name"] != "Wregoe ZR-I d10-6" || lay["departure"].(map[string]any)["planned"] != nil {
		t.Fatalf("board layover = %v", lay)
	}
	// Ten hours later it goes on.
	goesOn := departs.Add(10 * time.Hour)
	view = w.ok(w.web(w.owner, http.MethodPatch, "/timetables/"+id+"/stops/2", `{"departAt":"`+rfc(goesOn)+`"}`))
	if s := stop(view, 2); s["layover"] != true || s["note"] != "Sleep" || s["planned"].(map[string]any)["departure"] != rfc(goesOn) {
		t.Fatalf("layover = %v", s)
	}
	if s := stop(view, 5)["planned"].(map[string]any); s["arrival"] != rfc(goesOn.Add(40*time.Minute)) {
		t.Fatalf("planned arrival = %v", s)
	}
	// Back to an ordinary stop drops the time and the note.
	view = w.ok(w.web(w.owner, http.MethodPatch, "/timetables/"+id+"/stops/2", `{"layover":false}`))
	if s := stop(view, 2); s["layover"] != false || s["note"] != "" || s["departAt"] != nil {
		t.Fatalf("ordinary again = %v", s)
	}
	code, body = w.web(w.owner, http.MethodPatch, "/timetables/"+id, `{"name":"  "}`)
	w.fails(http.StatusBadRequest, codeOf(timetable.ErrInvalidName), code, body)
	if v := w.ok(w.web(w.owner, http.MethodPatch, "/timetables/"+id, `{"name":"Colonia run","status":"archived"}`)); v["name"] != "Colonia run" || v["status"] != "archived" {
		t.Fatalf("archived = %v", v)
	}
	if v := w.ok(w.web(w.owner, http.MethodPatch, "/timetables/"+id, `{"status":"active"}`)); v["status"] != "active" || v["endedAt"] != nil {
		t.Fatalf("active again = %v", v)
	}
	if code, _ := w.web(w.owner, http.MethodDelete, "/timetables/"+id, ""); code != http.StatusNoContent {
		t.Fatalf("delete: %d", code)
	}
	code, body = w.public("/public/timetables/" + id)
	w.fails(http.StatusNotFound, codeOf(timetable.ErrTimetableNotFound), code, body)
}

func TestJournalMovesTheTimetable(t *testing.T) {
	w := newWorld(t)
	now := time.Now().UTC().Truncate(time.Second)
	view := w.importRoute(`,"departAt":"` + rfc(now.Add(-time.Hour)) + `"`)
	id := view["id"].(string)
	changed, stopWatching := services.Subscribe(uuid.MustParse(id))
	defer stopWatching()
	expect := func(what string) {
		t.Helper()
		select {
		case <-changed:
		case <-time.After(time.Second):
			t.Fatalf("no notice after %s", what)
		}
	}
	jump := func(body, system, address string, requested, departs time.Time) string {
		fields := fmt.Sprintf(`"marketId":"3706017536","type":"jump","body":%q,"timestamp":"%s","departureTime":"%s"`, body, rfc(requested), rfc(departs))
		if system != "" {
			fields += fmt.Sprintf(`,"system":%q,"systemAddress":%s`, system, address)
		}
		return "{" + fields + "}"
	}
	cancel := func(at time.Time) string {
		return `{"marketId":"3706017536","type":"cancel","timestamp":"` + rfc(at) + `"}`
	}

	// Plotted an hour ago, departed 35 minutes later: a busy server.
	first := jump("Wregoe NV-T b46-0", "Wregoe NV-T b46-0", addrWregoeNV, now.Add(-time.Hour), now.Add(-25*time.Minute))
	w.ok(w.app(w.owner, "/carrier/connector/jump", first))
	expect("a jump")
	view = w.ok(w.public("/public/timetables/" + id))
	if pos := view["position"].(map[string]any); pos["stop"] != 1.0 || pos["pending"] != nil {
		t.Fatalf("position after the first jump = %v", pos)
	}
	if s := stop(view, 1); s["actual"].(map[string]any)["arrival"] != rfc(now.Add(-25*time.Minute)) || s["arrivalDelay"] != 35.0 || s["arrivalBand"] != "late" {
		t.Fatalf("stop 1 = %v", s)
	}
	if codes := noticeCodes(view); len(codes) != 1 || codes[0] != timetable.CodeServerLoad {
		t.Fatalf("notices = %v", codes)
	}
	if view["departureLocked"] != true || view["firstEditable"] != 1.0 {
		t.Fatalf("locks: %v %v", view["departureLocked"], view["firstEditable"])
	}
	code, body := w.web(w.owner, http.MethodPatch, "/timetables/"+id, `{"departAt":null}`)
	w.fails(http.StatusBadRequest, codeOf(timetable.ErrDepartureLocked), code, body)
	// The same journal line again changes nothing; it is one sample.
	w.ok(w.app(w.owner, "/carrier/connector/jump", first))
	var samples int64
	db.DB.Model(&entities.CarrierJumpSample{}).Count(&samples)
	if samples != 1 {
		t.Fatalf("samples = %d", samples)
	}

	// An older app names the body only; the jump is still counting down, a normal 15 minutes,
	// so the server isn't busy any more.
	w.ok(w.app(w.owner, "/carrier/connector/jump", jump("Wregoe ZR-I d10-6 A 2", "", "", now.Add(-2*time.Minute), now.Add(13*time.Minute))))
	view = w.ok(w.public("/public/timetables/" + id))
	if pos := view["position"].(map[string]any); pos["stop"] != 1.0 || pos["pending"] != 2.0 || pos["departs"] != rfc(now.Add(13*time.Minute)) {
		t.Fatalf("position while counting down = %v", pos)
	}
	code, body = w.web(w.owner, http.MethodPatch, "/timetables/"+id+"/stops/1", `{"layover":true}`)
	w.fails(http.StatusBadRequest, codeOf(timetable.ErrStopPassed), code, body)

	// Cancelled before it departs.
	w.ok(w.app(w.owner, "/carrier/connector/jump", cancel(now.Add(-time.Minute))))
	view = w.ok(w.public("/public/timetables/" + id))
	if pos := view["position"].(map[string]any); pos["stop"] != 1.0 || pos["pending"] != nil {
		t.Fatalf("after the cancel = %v", pos)
	}
	if codes := noticeCodes(view); len(codes) != 1 || codes[0] != timetable.CodeJumpCancelled {
		t.Fatalf("notices after the cancel = %v", codes)
	}
	db.DB.Model(&entities.CarrierJumpSample{}).Where("cancelled = ?", true).Count(&samples)
	if samples != 1 {
		t.Fatalf("cancelled samples = %d", samples)
	}

	// A member's journal sees the carrier further along: the owner's app was off for a jump.
	w.ok(w.app(w.member, "/carrier/connector/seen", `{"marketId":"3706017536","timestamp":"`+rfc(now.Add(-50*time.Second))+`","system":"HD 102897"}`))
	view = w.ok(w.public("/public/timetables/" + id))
	if s2, s3, s4 := stop(view, 2), stop(view, 3), stop(view, 4); s2["skipped"] != true || s3["skipped"] != true || s4["sighted"] != true {
		t.Fatalf("skips: %v %v %v", s2["skipped"], s3["skipped"], s4["sighted"])
	}
	if pos := view["position"].(map[string]any); pos["stop"] != 4.0 {
		t.Fatalf("position after the sighting = %v", pos)
	}
	if codes := noticeCodes(view); len(codes) != 1 {
		t.Fatalf("notices after the sighting = %v", codes)
	}

	// Off the route, cancelled, then to the end.
	w.ok(w.app(w.owner, "/carrier/connector/jump", jump("Colonia", "Colonia", "3238296097059", now.Add(-40*time.Second), now.Add(15*time.Minute))))
	view = w.ok(w.public("/public/timetables/" + id))
	if n := view["notices"].([]any); len(n) != 1 || n[0].(map[string]any)["code"] != timetable.CodeOffRoute || n[0].(map[string]any)["text"] != "Colonia" {
		t.Fatalf("off route = %v", n)
	}
	w.ok(w.app(w.owner, "/carrier/connector/jump", cancel(now.Add(-30*time.Second))))
	if codes := noticeCodes(w.ok(w.public("/public/timetables/" + id))); len(codes) != 1 || codes[0] != timetable.CodeJumpCancelled {
		t.Fatalf("after cancelling the detour = %v", codes)
	}
	// The last jump ends the route and its notices.
	w.ok(w.app(w.owner, "/carrier/connector/jump", jump("HIP 58832 A 1", "HIP 58832", addrHIP58832, now.Add(-20*time.Second), now.Add(-time.Second))))
	view = w.ok(w.public("/public/timetables/" + id))
	if view["status"] != "done" || view["done"] != true {
		t.Fatalf("status at the end = %v %v", view["status"], view["done"])
	}
	if codes := noticeCodes(view); len(codes) != 0 {
		t.Fatalf("notices at the end = %v", codes)
	}
	board := w.ok(w.public("/public/timetables"))["timetables"].([]any)
	if len(board) != 1 || board[0].(map[string]any)["state"] != "done" {
		t.Fatalf("board at the end = %v", board)
	}
}

func TestNoticesAndLatePlots(t *testing.T) {
	w := newWorld(t)
	view := w.importRoute(`,"departAt":"` + rfc(time.Now().Add(-2*time.Hour)) + `"`)
	id := view["id"].(string)
	code, body := w.web(w.member, http.MethodPost, "/timetables/"+id+"/notices", `{"code":"waiting-cargo"}`)
	w.fails(http.StatusForbidden, codeOf(timetable.ErrNotOwner), code, body)
	code, body = w.web(w.owner, http.MethodPost, "/timetables/"+id+"/notices", `{"code":"late-plot"}`)
	w.fails(http.StatusBadRequest, codeOf(timetable.ErrInvalidNotice), code, body)
	code, body = w.web(w.owner, http.MethodPost, "/timetables/"+id+"/notices", `{"code":"other","text":"  "}`)
	w.fails(http.StatusBadRequest, codeOf(timetable.ErrInvalidNote), code, body)
	w.ok(w.web(w.owner, http.MethodPost, "/timetables/"+id+"/notices", `{"code":"waiting-cargo","text":"ignored"}`))
	view = w.ok(w.web(w.owner, http.MethodPost, "/timetables/"+id+"/notices", `{"code":"other","text":"Fuel run first","position":2}`))
	notices := view["notices"].([]any)
	if len(notices) != 2 || notices[0].(map[string]any)["text"] != "" || notices[1].(map[string]any)["position"] != 2.0 || notices[1].(map[string]any)["kind"] != "owner" {
		t.Fatalf("notices = %v", notices)
	}

	// Two hours past the planned departure and nothing plotted: late.
	timetable.CheckLatePlots(db.DB, time.Now())
	view = w.ok(w.public("/public/timetables/" + id))
	if codes := noticeCodes(view); len(codes) != 3 || codes[2] != timetable.CodeLatePlot {
		t.Fatalf("after the check = %v", codes)
	}
	if pos := view["position"].(map[string]any); pos["latePlot"] != true || view["positionBand"] != "very-late" {
		t.Fatalf("late position = %v, band %v", pos, view["positionBand"])
	}
	// Clearing notices; the owner may clear automatic ones too.
	for _, n := range view["notices"].([]any) {
		w.ok(w.web(w.owner, http.MethodDelete, "/timetables/"+id+"/notices/"+n.(map[string]any)["id"].(string), ""))
	}
	code, body = w.web(w.owner, http.MethodDelete, "/timetables/"+id+"/notices/"+uuid.NewString(), "")
	w.fails(http.StatusBadRequest, codeOf(timetable.ErrInvalidNotice), code, body)
}

func TestPublicLiveStreams(t *testing.T) {
	w := newWorld(t)
	view := w.importRoute("")
	id := view["id"].(string)

	defer func(f, p, c time.Duration) { live.StreamFor, live.PingEvery, live.Coalesce = f, p, c }(live.StreamFor, live.PingEvery, live.Coalesce)
	live.StreamFor, live.PingEvery, live.Coalesce = 2*time.Second, 300*time.Millisecond, 50*time.Millisecond
	server := httptest.NewServer(w.router)
	defer server.Close()

	res, err := http.Get(server.URL + "/v1/public/timetables/" + id + "/live")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("stream: %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	lines := bufio.NewScanner(res.Body)
	next := func() string {
		for lines.Scan() {
			if event, ok := strings.CutPrefix(lines.Text(), "event: "); ok {
				return event
			}
		}
		return ""
	}
	if got := next(); got != "hello" {
		t.Fatalf("first event = %q", got)
	}
	w.ok(w.web(w.owner, http.MethodPatch, "/timetables/"+id, `{"name":"Renamed"}`))
	if got := next(); got != "changed" {
		t.Fatalf("after a change = %q", got)
	}
	if code, _ := w.public("/public/timetables/" + uuid.NewString() + "/live"); code != http.StatusNotFound {
		t.Fatalf("stream of an unknown timetable: %d", code)
	}
}
