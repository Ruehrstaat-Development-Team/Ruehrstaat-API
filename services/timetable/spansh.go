package timetable

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"ruehrstaat-backend/errors"
	"ruehrstaat-backend/services/galaxy"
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
	if raw.Status == "error" || raw.State == "failed" {
		return nil, ErrNoRoute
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
	for _, jump := range jumps {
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
			Waypoint:              bool(jump.IsDesiredDestination),
			IcyRing:               bool(jump.HasIcyRing),
			Pristine:              bool(jump.IsSystemPristine),
			TritiumInMarket:       int(jump.TritiumInMarket),
		}
		if n := len(route.Stops); n > 0 && sameSystem(route.Stops[n-1], stop) {
			route.joinLeg(stop)
			continue
		}
		route.Stops = append(route.Stops, stop)
	}
	if len(route.Stops) < 2 {
		return nil, ErrInvalidRoute
	}
	// The start and the end are "desired destinations" too; only those between are waypoints.
	route.Stops[0].Distance, route.Stops[0].Waypoint = 0, false
	route.Stops[len(route.Stops)-1].Waypoint = false
	return route, nil
}

func sameSystem(a, b RouteStop) bool {
	if a.SystemAddress != 0 && b.SystemAddress != 0 {
		return a.SystemAddress == b.SystemAddress
	}
	return strings.EqualFold(a.Name, b.Name)
}

// joinLeg takes up the leg that starts at the last stop. Spansh plots a route through several
// destinations leg by leg: it lists each destination twice, as the end of one leg and the start
// of the next (with what to restock there), and counts the distance left within the leg only.
func (r *Route) joinLeg(start RouteStop) {
	last := &r.Stops[len(r.Stops)-1]
	last.FuelInTank, last.TritiumInMarket = start.FuelInTank, start.TritiumInMarket
	last.MustRestock = last.MustRestock || start.MustRestock
	last.RestockAmount = max(last.RestockAmount, start.RestockAmount)
	for i := range r.Stops {
		r.Stops[i].DistanceToDestination += start.DistanceToDestination
	}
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

const spanshAPI = "https://spansh.co.uk/api/"

// askSpansh sends form (a GET without one) and reads the answer, whatever its status.
func askSpansh(ctx context.Context, path string, form url.Values) (int, []byte, *errors.RstError) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	method, body := http.MethodGet, io.Reader(nil)
	if form != nil {
		method, body = http.MethodPost, strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, spanshAPI+path, body)
	if err != nil {
		log.Println("spansh:", err)
		return 0, nil, ErrSpanshUnavailable
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Ruehrstaat-Timetable/1")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		log.Println("spansh:", err)
		return 0, nil, ErrSpanshUnavailable
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, MaxExportBytes+1))
	if err != nil {
		log.Println("spansh:", err)
		return 0, nil, ErrSpanshUnavailable
	}
	return res.StatusCode, data, nil
}

// spanshFailure is the text of spansh's {"error": …} answer, "" for any other.
func spanshFailure(data []byte) string {
	var answer struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(data, &answer)
	return answer.Error
}

// FetchSpansh loads a plotted route from spansh's API. A variable so tests can answer instead.
var FetchSpansh = func(ctx context.Context, job string) ([]byte, *errors.RstError) {
	status, data, rstErr := askSpansh(ctx, "results/"+job, nil)
	switch {
	case rstErr != nil:
		return nil, rstErr
	case status == http.StatusNotFound:
		return nil, ErrSpanshNotFound
	case status == http.StatusAccepted:
		return nil, ErrRouteNotReady
	case status == http.StatusBadRequest && spanshFailure(data) != "":
		log.Println("spansh couldn't plot", job+":", spanshFailure(data))
		return nil, ErrNoRoute
	case status != http.StatusOK:
		log.Println("spansh answered", status, "for", job)
		return nil, ErrSpanshUnavailable
	case len(data) > MaxExportBytes:
		return nil, ErrInvalidRoute
	}
	return data, nil
}

// A fleet carrier's hold, and its mass without anything in it, as spansh's router takes them.
const (
	CarrierCapacity = 25000
	carrierMass     = 25000
)

// MaxPlotSystems caps the systems of a route to plot, the start included.
const MaxPlotSystems = 20

// PlotSystems checks the systems a route is to lead through, the start first.
func PlotSystems(names []string) ([]string, *errors.RstError) {
	if len(names) < 2 || len(names) > MaxPlotSystems {
		return nil, ErrInvalidSystems
	}
	out := make([]string, len(names))
	for i, name := range names {
		name = strings.Join(strings.Fields(name), " ")
		if name == "" || utf8.RuneCountInString(name) > maxNameRunes || i > 0 && strings.EqualFold(name, out[i-1]) {
			return nil, ErrInvalidSystems
		}
		out[i] = name
	}
	return out, nil
}

// PlotSpansh has spansh plot a fleet carrier route through systems and returns the job to fetch
// it with. used is the space taken on the carrier: the heavier it is, the more tritium it burns.
// Spansh works out the tritium needed from the start. A variable so tests can answer instead.
var PlotSpansh = func(ctx context.Context, systems []string, used int) (string, *errors.RstError) {
	status, data, rstErr := askSpansh(ctx, "fleetcarrier/route", url.Values{
		"source":                  systems[:1],
		"destinations":            systems[1:],
		"capacity":                {strconv.Itoa(CarrierCapacity)},
		"mass":                    {strconv.Itoa(carrierMass)},
		"capacity_used":           {strconv.Itoa(used)},
		"calculate_starting_fuel": {"1"},
	})
	if rstErr != nil {
		return "", rstErr
	}
	if status == http.StatusBadRequest {
		failure := spanshFailure(data)
		switch {
		case strings.Contains(failure, "starting system"):
			return "", ErrUnknownStart
		case strings.Contains(failure, "destination system"):
			return "", ErrUnknownDestination
		case failure != "":
			log.Println("spansh refused a route:", failure)
			return "", ErrNoRoute
		}
	}
	var queued struct {
		Job string `json:"job"`
	}
	if status != http.StatusOK && status != http.StatusAccepted || json.Unmarshal(data, &queued) != nil || !jobPattern.MatchString(queued.Job) {
		log.Println("spansh answered", status, "to a route to plot")
		return "", ErrSpanshUnavailable
	}
	return strings.ToUpper(queued.Job), nil
}

const maxSuggestions = 10

// SearchSystems lists systems whose names start with text. A variable so tests can answer instead.
var SearchSystems = func(ctx context.Context, text string) ([]string, *errors.RstError) {
	status, data, rstErr := askSpansh(ctx, "systems?"+url.Values{"q": {text}}.Encode(), nil)
	if rstErr != nil {
		return nil, rstErr
	}
	names := []string{}
	if status != http.StatusOK || json.Unmarshal(data, &names) != nil {
		log.Println("spansh answered", status, "to a system search")
		return nil, ErrSpanshUnavailable
	}
	return names[:min(len(names), maxSuggestions)], nil
}

// SystemAt names the system a carrier's location lies in: the location itself or, when it is
// one of the system's bodies, the part of its name spansh knows as a system. "" when there is
// none, as for bodies with their own names.
func SystemAt(ctx context.Context, location string) (string, *errors.RstError) {
	if system, ok := galaxy.ProceduralSystem(location); ok {
		return system, nil
	}
	words := strings.Fields(location)
	// A body's name adds at most a star, a planet and two levels of moons.
	for n := len(words); n > 0 && n >= len(words)-4; n-- {
		name := strings.Join(words[:n], " ")
		found, err := SearchSystems(ctx, name)
		if err != nil {
			return "", err
		}
		for _, system := range found {
			if strings.EqualFold(system, name) {
				return system, nil
			}
		}
	}
	return "", nil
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
