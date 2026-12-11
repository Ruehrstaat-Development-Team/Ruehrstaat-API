package logistics

import (
	"context"
	"net/http"
	"testing"
	"time"

	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/services/logistics"
	"ruehrstaat-backend/services/timetable"

	"github.com/google/uuid"
)

// route stores a two-jump timetable of a carrier.
func (w *world) route(carrier uuid.UUID, name string) uuid.UUID {
	w.t.Helper()
	id := uuid.New()
	depart := time.Now().Add(time.Hour)
	if err := db.DB.Create(&entities.CarrierRoute{
		ID: id, CarrierID: carrier, Name: name, Status: entities.RouteActive, DepartAt: &depart,
		Distance: 900, Jumps: 2, CreatedByID: w.owner.user.ID,
	}).Error; err != nil {
		w.t.Fatal(err)
	}
	stops := []entities.CarrierRouteStop{
		{RouteID: id, Position: 0, Name: "Sowiio", DistanceToDestination: 900},
		{RouteID: id, Position: 1, Name: "Wregoe NV-T b46-0", Distance: 450, DistanceToDestination: 450},
		{RouteID: id, Position: 2, Name: "HIP 34138", Distance: 450},
	}
	if err := db.DB.Create(&stops).Error; err != nil {
		w.t.Fatal(err)
	}
	return id
}

func TestLinkRoute(t *testing.T) {
	w := newWorld(t)
	op := w.ok(w.web(w.hauler, http.MethodPost, "/logistics/operations", `{"type":"trade","name":"Gold run","system":"HIP 34138","targets":[{"commodity":"gold","required":5000}]}`))
	id := op["id"].(string)
	carrier := w.carrier.String()
	path := "/logistics/operations/" + id + "/carriers/" + carrier + "/route"
	route := w.route(w.carrier, "To HIP 34138")
	body := `{"routeId":"` + route.String() + `"}`

	if code, _ := w.web(w.owner, http.MethodPut, path, body); code != http.StatusNotFound {
		t.Fatalf("linked before the carrier joined: %d", code)
	}
	w.ok(w.web(w.owner, http.MethodPut, "/logistics/operations/"+id+"/carriers/"+carrier, ""))

	// Nobody else's carrier's timetable, and no timetable that isn't there.
	other := uuid.New()
	if err := db.DB.Exec(`INSERT INTO carriers (id, market_id, name, callsign, current_location) VALUES (?, '1', 'Other', 'OTH-001', 'Sol')`, other).Error; err != nil {
		t.Fatal(err)
	}
	if code, _ := w.web(w.owner, http.MethodPut, path, `{"routeId":"`+w.route(other, "Elsewhere").String()+`"}`); code != http.StatusBadRequest {
		t.Fatalf("linked another carrier's timetable: %d", code)
	}
	if code, _ := w.web(w.owner, http.MethodPut, path, `{"routeId":"`+uuid.NewString()+`"}`); code != http.StatusNotFound {
		t.Fatalf("linked a missing timetable: %d", code)
	}
	// The stranger neither owns the carrier nor made the operation; the creator may.
	if code, _ := w.web(w.outside, http.MethodPut, path, body); code != http.StatusForbidden {
		t.Fatalf("outsider linked: %d", code)
	}

	changed, stop := logistics.Subscribe(mustUUID(t, id))
	defer stop()
	op = w.ok(w.web(w.hauler, http.MethodPut, path, body))
	<-changed
	linked := op["carriers"].([]any)[0].(map[string]any)["route"].(map[string]any)
	if linked["id"] != route.String() || linked["from"] != "Sowiio" || linked["to"] != "HIP 34138" || linked["jumps"] != float64(2) {
		t.Fatalf("route = %v", linked)
	}

	// A change to the timetable reaches the operation's page.
	timetable.RoutesChanged = func(ctx context.Context, ids []uuid.UUID) { logistics.NotifyRoutes(ctx, db.DB, ids...) }
	defer func() { timetable.RoutesChanged = nil }()
	timetable.NotifyRoutes(t.Context(), route)
	select {
	case <-changed:
	case <-time.After(time.Second):
		t.Fatal("no notice after a timetable change")
	}

	// A deleted timetable drops out; null unlinks.
	if err := db.DB.Where("route_id = ?", route).Delete(&entities.CarrierRouteStop{}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.DB.Delete(&entities.CarrierRoute{ID: route}).Error; err != nil {
		t.Fatal(err)
	}
	op = w.ok(w.web(w.owner, http.MethodGet, "/logistics/operations/"+id, ""))
	if r := op["carriers"].([]any)[0].(map[string]any)["route"]; r != nil {
		t.Fatalf("deleted route still shown: %v", r)
	}
	op = w.ok(w.web(w.owner, http.MethodPut, path, `{"routeId":null}`))
	if r := op["carriers"].([]any)[0].(map[string]any)["route"]; r != nil {
		t.Fatalf("unlinked route still shown: %v", r)
	}
}
