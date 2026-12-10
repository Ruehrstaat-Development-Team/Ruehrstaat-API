package timetable

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"ruehrstaat-backend/errors"
)

// Spansh's fleet carrier router answers a plotted route as {job, status, state, result}; its
// "export" button saves the same JSON. Numbers come as numbers or strings (id64 of a jump is a
// string), and flags as booleans or 0/1, so they are read leniently.

const (
	maxStops     = 1001 // 1000 jumps
	maxNameRunes = 128
	// MaxExportBytes caps an uploaded or fetched export. A 1000-jump route is about 450 KiB.
	MaxExportBytes = 2 << 20
)

// Route is a spansh route as the timetable keeps it.
type Route struct {
	Job   string
	Stops []RouteStop
}

type RouteStop struct {
	Name                  string
	SystemAddress         int64
	X, Y, Z               float64
	Distance              float64
	DistanceToDestination float64
	FuelUsed              int
	FuelInTank            int
	MustRestock           bool
	RestockAmount         int
	Waypoint              bool
	IcyRing               bool
	Pristine              bool
	TritiumInMarket       int
}

type spanshResult struct {
	Job    string `json:"job"`
	Status string `json:"status"`
	State  string `json:"state"`
	Result *struct {
		Jumps []spanshJump `json:"jumps"`
	} `json:"result"`
}

type spanshJump struct {
	Name                  string    `json:"name"`
	ID64                  flexInt   `json:"id64"`
	X                     flexFloat `json:"x"`
	Y                     flexFloat `json:"y"`
	Z                     flexFloat `json:"z"`
	Distance              flexFloat `json:"distance"`
	DistanceToDestination flexFloat `json:"distance_to_destination"`
	FuelUsed              flexInt   `json:"fuel_used"`
	FuelInTank            flexInt   `json:"fuel_in_tank"`
	MustRestock           flexBool  `json:"must_restock"`
	RestockAmount         flexInt   `json:"restock_amount"`
	IsDesiredDestination  flexBool  `json:"is_desired_destination"`
	HasIcyRing            flexBool  `json:"has_icy_ring"`
	IsSystemPristine      flexBool  `json:"is_system_pristine"`
	TritiumInMarket       flexInt   `json:"tritium_in_market"`
}

// ParseSpansh reads a spansh fleet carrier result (the export file or the API's answer).
func ParseSpansh(data []byte) (*Route, *errors.RstError) {
	var raw spanshResult
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, ErrInvalidRoute
	}
	if raw.Result == nil && raw.Status == "" {
		return nil, ErrInvalidRoute
	}
	if raw.Status != "" && raw.Status != "ok" || raw.State != "" && raw.State != "completed" || raw.Result == nil {
		return nil, ErrRouteNotReady
	}
	jumps := raw.Result.Jumps
	if len(jumps) < 2 || len(jumps) > maxStops {
		return nil, ErrInvalidRoute
	}
	route := &Route{Job: strings.TrimSpace(raw.Job), Stops: make([]RouteStop, 0, len(jumps))}
	if len(route.Job) > 64 {
		route.Job = ""
	}
	for i, jump := range jumps {
		name := strings.TrimSpace(jump.Name)
		if name == "" || len([]rune(name)) > maxNameRunes {
			return nil, ErrInvalidRoute
		}
		stop := RouteStop{
			Name:                  name,
			SystemAddress:         int64(jump.ID64),
			X:                     float64(jump.X),
			Y:                     float64(jump.Y),
			Z:                     float64(jump.Z),
			Distance:              float64(jump.Distance),
			DistanceToDestination: float64(jump.DistanceToDestination),
			FuelUsed:              int(jump.FuelUsed),
			FuelInTank:            int(jump.FuelInTank),
			MustRestock:           bool(jump.MustRestock),
			RestockAmount:         int(jump.RestockAmount),
			// The start is a "desired destination" too; only the stops after it are waypoints.
			Waypoint:        bool(jump.IsDesiredDestination) && i > 0 && i < len(jumps)-1,
			IcyRing:         bool(jump.HasIcyRing),
			Pristine:        bool(jump.IsSystemPristine),
			TritiumInMarket: int(jump.TritiumInMarket),
		}
		if i == 0 {
			stop.Distance = 0
		}
		route.Stops = append(route.Stops, stop)
	}
	return route, nil
}

// Totals are the route's light years, jumps and tritium burnt.
func (r *Route) Totals() (distance float64, jumps int, tritium int) {
	for _, s := range r.Stops {
		distance += s.Distance
		tritium += s.FuelUsed
	}
	return math.Round(distance*100) / 100, len(r.Stops) - 1, tritium
}

// jobPattern is a spansh job ID; its result links end in one.
var jobPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// SpanshJob takes the job ID from a results link
// ("https://spansh.co.uk/fleet-carrier/results/<job>?…") or a bare ID.
func SpanshJob(link string) (string, bool) {
	link = strings.TrimSpace(link)
	if jobPattern.MatchString(link) {
		return strings.ToUpper(link), true
	}
	rest, ok := strings.CutPrefix(link, "https://")
	if !ok {
		rest, ok = strings.CutPrefix(link, "http://")
	}
	if !ok {
		return "", false
	}
	host, path, _ := strings.Cut(rest, "/")
	if host != "spansh.co.uk" && host != "www.spansh.co.uk" {
		return "", false
	}
	path, _, _ = strings.Cut(path, "?")
	path, _, _ = strings.Cut(path, "#")
	parts := strings.Split(strings.Trim(path, "/"), "/")
	job := parts[len(parts)-1]
	if !jobPattern.MatchString(job) {
		return "", false
	}
	return strings.ToUpper(job), true
}

// FetchSpansh loads a plotted route from spansh's API. A variable so tests can answer instead.
var FetchSpansh = func(ctx context.Context, job string) ([]byte, *errors.RstError) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://spansh.co.uk/api/results/"+job, nil)
	if err != nil {
		return nil, ErrInvalidLink
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Ruehrstaat-Timetable/1")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		log.Println("spansh:", err)
		return nil, ErrSpanshUnavailable
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusNotFound:
		return nil, ErrSpanshNotFound
	case res.StatusCode == http.StatusAccepted:
		return nil, ErrRouteNotReady
	case res.StatusCode != http.StatusOK:
		log.Println("spansh answered", res.StatusCode, "for", job)
		return nil, ErrSpanshUnavailable
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, MaxExportBytes+1))
	if err != nil {
		return nil, ErrSpanshUnavailable
	}
	if len(data) > MaxExportBytes {
		return nil, ErrInvalidRoute
	}
	return data, nil
}

type flexInt int64

// UnmarshalJSON keeps integers exact: an id64 may need more bits than a float64 holds.
func (v *flexInt) UnmarshalJSON(data []byte) error {
	text := strings.Trim(string(bytes.TrimSpace(data)), `"`)
	if text == "" || text == "null" {
		*v = 0
		return nil
	}
	if i, err := strconv.ParseInt(text, 10, 64); err == nil {
		*v = flexInt(i)
		return nil
	}
	f, err := flexNumber(data)
	*v = flexInt(math.Round(f))
	return err
}

type flexFloat float64

func (v *flexFloat) UnmarshalJSON(data []byte) error {
	f, err := flexNumber(data)
	*v = flexFloat(f)
	return err
}

// flexNumber reads 12, 12.5, "12" or null (0).
func flexNumber(data []byte) (float64, error) {
	text := strings.Trim(string(bytes.TrimSpace(data)), `"`)
	if text == "" || text == "null" {
		return 0, nil
	}
	f, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return 0, fmt.Errorf("not a number: %s", text)
	}
	return f, nil
}

type flexBool bool

func (v *flexBool) UnmarshalJSON(data []byte) error {
	switch strings.Trim(string(bytes.TrimSpace(data)), `"`) {
	case "true", "1":
		*v = true
	case "false", "0", "", "null":
		*v = false
	default:
		return fmt.Errorf("not a flag: %s", data)
	}
	return nil
}
