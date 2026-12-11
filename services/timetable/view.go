package timetable

import (
	"cmp"
	"slices"
	"strconv"
	"time"

	"ruehrstaat-backend/db/entities"
	carriers "ruehrstaat-backend/services/carrier"
	"ruehrstaat-backend/services/galaxy"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type CarrierRef struct {
	ID              uuid.UUID `json:"id"`
	Name            string    `json:"name"`
	Callsign        string    `json:"callsign"`
	CurrentLocation string    `json:"currentLocation"`
	Owner           string    `json:"owner,omitempty"`
}

type StopView struct {
	Position              int        `json:"position"`
	Name                  string     `json:"name"`
	SystemAddress         string     `json:"systemAddress"` // a string: id64 may not fit a JavaScript number
	Distance              float64    `json:"distance"`
	DistanceToDestination float64    `json:"distanceToDestination"`
	Waypoint              bool       `json:"waypoint"`
	IcyRing               bool       `json:"icyRing"`
	Pristine              bool       `json:"pristine"`
	TritiumInMarket       int        `json:"tritiumInMarket"`
	Layover               bool       `json:"layover"`
	DepartAt              *time.Time `json:"departAt"`
	Note                  string     `json:"note"`
	Skipped               bool       `json:"skipped"`
	Sighted               bool       `json:"sighted"`
	StopSchedule
	ArrivalBand   string `json:"arrivalBand"`
	DepartureBand string `json:"departureBand"`
	// For the carrier's owner and admins only: spansh counts the fuel depot alone, so a
	// restock mostly means moving tritium from the hold into the depot.
	FuelUsed      *int `json:"fuelUsed,omitempty"`
	FuelInTank    *int `json:"fuelInTank,omitempty"`
	MustRestock   bool `json:"mustRestock,omitempty"`
	RestockAmount *int `json:"restockAmount,omitempty"`
}

type NoticeView struct {
	ID        uuid.UUID `json:"id"`
	Kind      string    `json:"kind"`
	Code      string    `json:"code"`
	Text      string    `json:"text"`
	Position  int       `json:"position"`
	CreatedAt time.Time `json:"createdAt"`
}

// CountdownView is how long jumps count down right now.
type CountdownView struct {
	// Seconds a jump plotted now is predicted to count down.
	Now int `json:"now"`
	// The game's countdown when it isn't busy.
	Base int `json:"base"`
	// Jumps of the last two hours the prediction comes from (0: the usual load for the hour).
	Samples int  `json:"samples"`
	High    bool `json:"high"`
}

type RestockView struct {
	Stops  int `json:"stops"`
	Amount int `json:"amount"`
}

type TimetableView struct {
	ID          uuid.UUID            `json:"id"`
	Name        string               `json:"name"`
	Status      entities.RouteStatus `json:"status"`
	SpanshJob   string               `json:"spanshJob"`
	Carrier     CarrierRef           `json:"carrier"`
	DepartAt    *time.Time           `json:"departAt"`
	Distance    float64              `json:"distance"`
	Jumps       int                  `json:"jumps"`
	TritiumUsed int                  `json:"tritiumUsed"`
	CreatedAt   time.Time            `json:"createdAt"`
	EndedAt     *time.Time           `json:"endedAt"`
	CanEdit     bool                 `json:"canEdit"`
	// The first stop whose plan can still change, and whether the departure can.
	FirstEditable   int           `json:"firstEditable"`
	DepartureLocked bool          `json:"departureLocked"`
	Position        Position      `json:"position"`
	Done            bool          `json:"done"`
	PositionBand    string        `json:"positionBand"`
	Progress        float64       `json:"progress"`
	Countdown       CountdownView `json:"countdown"`
	// Seconds this carrier's owner usually takes from arriving to plotting the next jump.
	Turnaround int `json:"turnaround"`
	// Where the carrier is when that isn't where the route has it.
	OffRoute *string      `json:"offRoute"`
	Stops    []StopView   `json:"stops"`
	Notices  []NoticeView `json:"notices"`
	Restock  *RestockView `json:"restock,omitempty"`
}

func countdownView(p *Predictor) CountdownView {
	_, n, _ := p.Recent()
	return CountdownView{
		Now:     int(p.Countdown(p.Now()) / time.Second),
		Base:    int(p.Base() / time.Second),
		Samples: n,
		High:    p.HighLoad(),
	}
}

func carrierRef(c *entities.Carrier) CarrierRef {
	ref := CarrierRef{ID: c.ID, Name: c.Name, Callsign: c.Callsign, CurrentLocation: c.CurrentLocation}
	if c.Owner != nil {
		ref.Owner = c.Owner.CmdrName
	}
	return ref
}

func noticeViews(notices []entities.CarrierRouteNotice) []NoticeView {
	out := make([]NoticeView, 0, len(notices))
	for _, n := range notices {
		out = append(out, NoticeView{ID: n.ID, Kind: n.Kind, Code: n.Code, Text: n.Text, Position: n.Position, CreatedAt: n.CreatedAt})
	}
	return out
}

// progress is the share of the route's light years behind the carrier.
func progress(stops []entities.CarrierRouteStop, at int) float64 {
	var done, total float64
	for i, s := range stops {
		total += s.Distance
		if i <= at {
			done += s.Distance
		}
	}
	if total == 0 {
		return 0
	}
	return done / total
}

// offRoute is where the carrier is when the route doesn't have it there: neither at the stop
// it last reached nor jumping to the next one. A location recorded before the carrier reached
// that stop is older than the jump there: until a journal records it somewhere else after
// that, the jump went as the route says.
func offRoute(c *entities.Carrier, stops []entities.CarrierRouteStop, pos Position) *string {
	loc := c.CurrentLocation
	if loc == "" || galaxy.InSystem(loc, stops[pos.Stop].Name) {
		return nil
	}
	if pos.Pending != nil && galaxy.InSystem(loc, stops[*pos.Pending].Name) {
		return nil
	}
	if arrived := stops[pos.Stop].ArrivedAt; arrived != nil && (c.LocationSince == nil || c.LocationSince.Before(*arrived)) {
		return nil
	}
	// Before the first jump the carrier may still be on its way to the start.
	return &loc
}

func loadCarrier(tx *gorm.DB, id uuid.UUID) (*entities.Carrier, error) {
	c := &entities.Carrier{}
	err := tx.Preload("Owner").Where("id = ?", id).First(c).Error
	return c, err
}

// LoadView builds the timetable page as viewer sees it (nil: a visitor).
func LoadView(tx *gorm.DB, route *entities.CarrierRoute, viewer *entities.User, now time.Time) (*TimetableView, error) {
	carrier, err := loadCarrier(tx, route.CarrierID)
	if err != nil {
		return nil, err
	}
	stops, err := loadStops(tx, route.ID)
	if err != nil {
		return nil, err
	}
	p, err := LoadPredictor(tx, now)
	if err != nil {
		return nil, err
	}
	notices, err := activeNotices(tx, route.ID)
	if err != nil {
		return nil, err
	}
	owner := carriers.CanManageCarrier(viewer, carrier)
	sched := Compute(route.DepartAt, modelStops(stops), p, route.CarrierID)

	view := &TimetableView{
		ID: route.ID, Name: route.Name, Status: route.Status, SpanshJob: route.SpanshJob, Carrier: carrierRef(carrier),
		DepartAt: route.DepartAt, Distance: route.Distance, Jumps: route.Jumps, TritiumUsed: route.TritiumUsed,
		CreatedAt: route.CreatedAt, EndedAt: route.EndedAt,
		CanEdit:         owner,
		FirstEditable:   FirstEditable(stops),
		DepartureLocked: DepartureLocked(stops),
		Position:        sched.Position,
		Done:            sched.Done,
		PositionBand:    Band(sched.Position.Delay),
		Progress:        progress(stops, sched.Position.Stop),
		Countdown:       countdownView(p),
		Turnaround:      int(p.Turnaround(route.CarrierID) / time.Second),
		Notices:         noticeViews(notices[route.ID]),
		Stops:           make([]StopView, len(stops)),
	}
	if route.Status == entities.RouteActive && !sched.Done {
		view.OffRoute = offRoute(carrier, stops, sched.Position)
	}
	restock := RestockView{}
	for i, s := range stops {
		sv := StopView{
			Position: s.Position, Name: s.Name, SystemAddress: strconv.FormatInt(s.SystemAddress, 10),
			Distance: s.Distance, DistanceToDestination: s.DistanceToDestination,
			Waypoint: s.Waypoint, IcyRing: s.IcyRing, Pristine: s.Pristine, TritiumInMarket: s.TritiumInMarket,
			Layover: s.Layover, DepartAt: s.DepartAt, Note: s.Note, Skipped: s.Skipped, Sighted: s.Sighted,
			StopSchedule:  sched.Stops[i],
			ArrivalBand:   Band(sched.Stops[i].ArrivalDelay),
			DepartureBand: Band(sched.Stops[i].DepartureDelay),
		}
		if owner {
			sv.FuelUsed, sv.FuelInTank = intPtr(s.FuelUsed), intPtr(s.FuelInTank)
			if s.MustRestock {
				sv.MustRestock, sv.RestockAmount = true, intPtr(s.RestockAmount)
				restock.Stops++
				restock.Amount += s.RestockAmount
			}
		}
		view.Stops[i] = sv
	}
	if owner {
		view.Restock = &restock
	}
	return view, nil
}

// TimePair is a planned time and the actual or forecast one.
type TimePair struct {
	Planned  *time.Time `json:"planned"`
	Forecast *time.Time `json:"forecast"`
	Delay    *int       `json:"delay"`
	Band     string     `json:"band"`
}

type LayoverRef struct {
	Position  int      `json:"position"`
	Name      string   `json:"name"`
	Arrival   TimePair `json:"arrival"`
	Departure TimePair `json:"departure"`
	NoStay    bool     `json:"noStay"`
}

// Board states of a route.
const (
	// Hasn't left the start, and no jump is plotted (the departure may be open).
	BoardPlanned = "planned"
	// A jump is plotted.
	BoardJumping = "jumping"
	// Between jumps at an ordinary stop.
	BoardWaiting = "waiting"
	// Staying at a layover (when it goes on may be open).
	BoardLayover = "layover"
	// The next jump is so overdue that its departure is unknown.
	BoardUnknown = "unknown"
	BoardDone    = "done"
	// Replaced or archived.
	BoardEnded = "ended"
)

// SummaryView is a route's row on the departures board.
type SummaryView struct {
	ID       uuid.UUID            `json:"id"`
	Name     string               `json:"name"`
	Status   entities.RouteStatus `json:"status"`
	Carrier  CarrierRef           `json:"carrier"`
	From     string               `json:"from"`
	To       string               `json:"to"`
	Jumps    int                  `json:"jumps"`
	Distance float64              `json:"distance"`
	State    string               `json:"state"`
	// Where the carrier is, and the stop it goes to next.
	At   string `json:"at"`
	Next string `json:"next"`
	// The carrier's next departure, and the arrival at the end of the route.
	Departure   TimePair    `json:"departure"`
	Arrival     TimePair    `json:"arrival"`
	NextLayover *LayoverRef `json:"nextLayover"`
	Notice      *NoticeView `json:"notice"`
	Progress    float64     `json:"progress"`
	EndedAt     *time.Time  `json:"endedAt"`
	CreatedAt   time.Time   `json:"createdAt"`
}

type BoardView struct {
	Countdown  CountdownView `json:"countdown"`
	Timetables []SummaryView `json:"timetables"`
}

// BoardFilter picks the routes of the board: by default the active ones and those that ended
// in the last day; with a carrier, that carrier's routes; Status "all" adds older ones.
type BoardFilter struct {
	Carrier *uuid.UUID
	All     bool
}

// LoadBoard builds the departures board.
func LoadBoard(tx *gorm.DB, filter BoardFilter, now time.Time) (*BoardView, error) {
	query := tx.Model(&entities.CarrierRoute{})
	if filter.Carrier != nil {
		query = query.Where("carrier_id = ?", *filter.Carrier)
	}
	if !filter.All {
		query = query.Where("status = ? OR (status = ? AND ended_at > ?)", entities.RouteActive, entities.RouteDone, now.Add(-BoardKeepsDone))
	}
	var routes []entities.CarrierRoute
	if err := query.Order("created_at DESC").Limit(100).Find(&routes).Error; err != nil {
		return nil, err
	}
	p, err := LoadPredictor(tx, now)
	if err != nil {
		return nil, err
	}
	rows, err := summaries(tx, routes, p)
	if err != nil {
		return nil, err
	}
	sortBoard(rows)
	return &BoardView{Countdown: countdownView(p), Timetables: rows}, nil
}

// LoadSummaries builds the board rows of these timetables, by id; deleted ones are missing.
func LoadSummaries(tx *gorm.DB, ids []uuid.UUID, now time.Time) (map[uuid.UUID]SummaryView, error) {
	rows := map[uuid.UUID]SummaryView{}
	if len(ids) == 0 {
		return rows, nil
	}
	var routes []entities.CarrierRoute
	if err := tx.Where("id IN ?", ids).Find(&routes).Error; err != nil {
		return nil, err
	}
	if len(routes) == 0 {
		return rows, nil
	}
	p, err := LoadPredictor(tx, now)
	if err != nil {
		return nil, err
	}
	list, err := summaries(tx, routes, p)
	if err != nil {
		return nil, err
	}
	for _, row := range list {
		rows[row.ID] = row
	}
	return rows, nil
}

// summaries builds the board rows of routes, in their order; routes whose carrier was deleted
// are left out.
func summaries(tx *gorm.DB, routes []entities.CarrierRoute, p *Predictor) ([]SummaryView, error) {
	rows := []SummaryView{}
	if len(routes) == 0 {
		return rows, nil
	}
	ids := make([]uuid.UUID, len(routes))
	carrierIDs := make([]uuid.UUID, len(routes))
	for i, r := range routes {
		ids[i], carrierIDs[i] = r.ID, r.CarrierID
	}
	var carrierList []entities.Carrier
	if err := tx.Preload("Owner").Where("id IN ?", carrierIDs).Find(&carrierList).Error; err != nil {
		return nil, err
	}
	byID := map[uuid.UUID]*entities.Carrier{}
	for i := range carrierList {
		byID[carrierList[i].ID] = &carrierList[i]
	}
	var allStops []entities.CarrierRouteStop
	if err := tx.Where("route_id IN ?", ids).Order("position ASC").Find(&allStops).Error; err != nil {
		return nil, err
	}
	stopsOf := map[uuid.UUID][]entities.CarrierRouteStop{}
	for _, s := range allStops {
		stopsOf[s.RouteID] = append(stopsOf[s.RouteID], s)
	}
	notices, err := activeNotices(tx, ids...)
	if err != nil {
		return nil, err
	}

	for _, r := range routes {
		c, stops := byID[r.CarrierID], stopsOf[r.ID]
		if c == nil || len(stops) < 2 {
			continue // the carrier was deleted
		}
		rows = append(rows, summary(r, c, stops, notices[r.ID], p))
	}
	return rows, nil
}

func summary(r entities.CarrierRoute, c *entities.Carrier, stops []entities.CarrierRouteStop, notices []entities.CarrierRouteNotice, p *Predictor) SummaryView {
	sched := Compute(r.DepartAt, modelStops(stops), p, r.CarrierID)
	pos := sched.Position
	last := len(stops) - 1
	s := SummaryView{
		ID: r.ID, Name: r.Name, Status: r.Status, Carrier: carrierRef(c),
		From: stops[0].Name, To: stops[last].Name, Jumps: r.Jumps, Distance: r.Distance,
		At: stops[pos.Stop].Name, Progress: progress(stops, pos.Stop), EndedAt: r.EndedAt, CreatedAt: r.CreatedAt,
	}
	end := sched.Stops[last]
	arrival := end.Actual.Arrival
	if arrival == nil {
		arrival = end.Forecast.Arrival
	}
	s.Arrival = TimePair{Planned: end.Planned.Arrival, Forecast: arrival, Delay: end.ArrivalDelay, Band: Band(end.ArrivalDelay)}
	if len(notices) > 0 {
		n := noticeViews(notices[:1])[0]
		s.Notice = &n
	}

	switch {
	case r.Status == entities.RouteReplaced || r.Status == entities.RouteArchived:
		s.State = BoardEnded
		return s
	case sched.Done:
		s.State = BoardDone
		return s
	}

	current := sched.Stops[pos.Stop]
	s.Departure = TimePair{Planned: current.Planned.Departure, Forecast: current.Forecast.Departure, Delay: current.DepartureDelay, Band: Band(current.DepartureDelay)}
	next := pos.Stop + 1
	if pos.Pending != nil {
		next = *pos.Pending
	}
	s.Next = stops[next].Name
	switch {
	case pos.Pending != nil:
		s.State = BoardJumping
	case pos.Overdue:
		s.State = BoardUnknown
	case pos.Stop == 0:
		// Its departure may still be open.
		s.State = BoardPlanned
	case stops[pos.Stop].Layover:
		s.State = BoardLayover
	default:
		s.State = BoardWaiting
	}
	// The next layover ahead (or the one the carrier stays at).
	from := pos.Stop
	if pos.Pending != nil {
		from = *pos.Pending
	}
	for i := max(from, 1); i < last; i++ {
		if !stops[i].Layover {
			continue
		}
		st := sched.Stops[i]
		arr := st.Actual.Arrival
		if arr == nil {
			arr = st.Forecast.Arrival
		}
		s.NextLayover = &LayoverRef{
			Position: i, Name: stops[i].Name, NoStay: st.NoStay,
			Arrival:   TimePair{Planned: st.Planned.Arrival, Forecast: arr, Delay: st.ArrivalDelay, Band: Band(st.ArrivalDelay)},
			Departure: TimePair{Planned: st.Planned.Departure, Forecast: st.Forecast.Departure, Delay: st.DepartureDelay, Band: Band(st.DepartureDelay)},
		}
		break
	}
	return s
}

// sortBoard puts routes under way first, by their next departure as forecast (open ones
// last), then the finished ones, newest first.
func sortBoard(rows []SummaryView) {
	rank := func(s SummaryView) int {
		switch s.State {
		case BoardDone:
			return 2
		case BoardEnded:
			return 3
		}
		if s.Departure.Forecast == nil {
			return 1
		}
		return 0
	}
	slices.SortStableFunc(rows, func(a, b SummaryView) int {
		if c := cmp.Compare(rank(a), rank(b)); c != 0 {
			return c
		}
		if a.Departure.Forecast != nil && b.Departure.Forecast != nil {
			return a.Departure.Forecast.Compare(*b.Departure.Forecast)
		}
		ea, eb := a.EndedAt, b.EndedAt
		if ea != nil && eb != nil {
			return eb.Compare(*ea)
		}
		return b.CreatedAt.Compare(a.CreatedAt)
	})
}
