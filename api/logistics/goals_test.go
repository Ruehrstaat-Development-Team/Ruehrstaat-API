package logistics

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// From the commander's journal: the Lhou Mans goal on 2026-05-18, with the time and end moved
// to now so it counts as recent.
func lhouMans(at time.Time, total, contribution int) string {
	return `{"timestamp":"` + at.Format(time.RFC3339) + `","goals":[{"id":848,"title":"Lhou Mans Starport Repairs Initiative","system":"Lhou Mans","station":"Ryman Enterprise",
		"expiry":"` + at.Add(60*time.Hour).Format(time.RFC3339) + `","complete":false,"total":` + itoa(total) + `,"contributors":23287,"topTier":"Tier 5","tierReached":"Tier 3",
		"contribution":` + itoa(contribution) + `,"percentile":75,"topRankSize":10,"inTopRank":false,"bonus":100000000}]}`
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func (w *world) list(s session, path string) []map[string]any {
	w.t.Helper()
	req := httptest.NewRequest(http.MethodGet, "https://api.example/v1"+path, nil)
	req.Header.Set("User-Agent", "Mozilla/5.0")
	req.Header.Set("Origin", "https://app.example")
	req.Header.Set("Authorization", "Bearer "+s.web)
	req.AddCookie(&http.Cookie{Name: "refresh_token", Value: s.refresh})
	rec := httptest.NewRecorder()
	w.router.ServeHTTP(rec, req)
	var list []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		w.t.Fatalf("%s: %d %s", path, rec.Code, rec.Body.String())
	}
	return list
}

func TestCommunityGoals(t *testing.T) {
	w := newWorld(t)
	now := time.Now().UTC().Truncate(time.Second)

	// An operation typed in before anyone's app reported the goal.
	typed := w.ok(w.web(w.hauler, http.MethodPost, "/logistics/operations",
		`{"type":"community-goal","name":"Lhou Mans repairs","system":"Lhou Mans","station":"Ryman Enterprise","targets":[{"commodity":"steel","fill":true}]}`))
	if typed["goal"] != nil {
		t.Fatalf("goal before any report: %v", typed["goal"])
	}
	// Linking an unknown goal fails, and so does a goal on another type.
	if code, _ := w.web(w.hauler, http.MethodPost, "/logistics/operations", `{"type":"community-goal","goalId":848,"targets":[{"commodity":"steel","fill":true}]}`); code != http.StatusNotFound {
		t.Fatalf("unknown goal: %d", code)
	}

	w.ok(w.app(w.hauler, "/logistics/connector/goals", lhouMans(now, 169061810, 1033)))
	// An older report changes nothing.
	w.ok(w.app(w.owner, "/logistics/connector/goals", lhouMans(now.Add(-time.Hour), 1, 5)))

	goals := w.list(w.hauler, "/logistics/goals")
	if len(goals) != 1 || goals[0]["id"] != 848.0 || goals[0]["total"] != 169061810.0 || goals[0]["station"] != "Ryman Enterprise" ||
		goals[0]["mine"].(map[string]any)["contribution"] != 1033.0 || len(goals[0]["operations"].([]any)) != 1 {
		t.Fatalf("goals = %v", goals)
	}
	if owner := w.list(w.owner, "/logistics/goals"); owner[0]["mine"].(map[string]any)["contribution"] != 5.0 {
		t.Fatalf("the owner's part = %v", owner[0]["mine"])
	}

	// The typed operation was linked by the station's name.
	op := w.ok(w.web(w.hauler, http.MethodGet, "/logistics/operations/"+typed["id"].(string), ""))
	goal, _ := op["goal"].(map[string]any)
	hauler := op["participants"].([]any)[0].(map[string]any)
	if goal == nil || goal["tierReached"] != "Tier 3" || hauler["goal"].(map[string]any)["contribution"] != 1033.0 || op["windowEnd"] == nil {
		t.Fatalf("linked op: goal = %v, hauler = %v", op["goal"], hauler)
	}

	// Created from the goal: its name, station, system and end.
	picked := w.ok(w.web(w.hauler, http.MethodPost, "/logistics/operations", `{"type":"community-goal","goalId":848,"targets":[{"commodity":"steel","fill":true}]}`))
	if picked["name"] != "Lhou Mans Starport Repairs Initiative" || picked["station"] != "Ryman Enterprise" || picked["system"] != "Lhou Mans" ||
		!strings.HasPrefix(picked["windowEnd"].(string), now.Add(60*time.Hour).Format("2006-01-02T15")) {
		t.Fatalf("picked = %v", picked)
	}
	if code, _ := w.web(w.hauler, http.MethodPost, "/logistics/operations", `{"type":"event","goalId":848,"name":"x","targets":[{"commodity":"wine","fill":true}]}`); code != http.StatusBadRequest {
		t.Fatalf("goal on an event: %d", code)
	}

	// A newer report moves the figures; unlinking clears the goal.
	w.ok(w.app(w.hauler, "/logistics/connector/goals", lhouMans(now.Add(time.Minute), 170000000, 2000)))
	op = w.ok(w.web(w.hauler, http.MethodGet, "/logistics/operations/"+picked["id"].(string), ""))
	if op["goal"].(map[string]any)["total"] != 170000000.0 || op["participants"].([]any)[0].(map[string]any)["goal"].(map[string]any)["contribution"] != 2000.0 {
		t.Fatalf("after a newer report: %v", op["goal"])
	}
	op = w.ok(w.web(w.hauler, http.MethodPatch, "/logistics/operations/"+picked["id"].(string), `{"goalId":0}`))
	if op["goal"] != nil || op["goalId"] != nil {
		t.Fatalf("after unlinking: %v", op["goal"])
	}
}
