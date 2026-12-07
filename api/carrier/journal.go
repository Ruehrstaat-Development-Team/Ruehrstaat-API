package carrier

import (
	"slices"
	"strings"
	"time"

	"ruehrstaat-backend/db/entities"
)

// How a journal update changed one part of a carrier.
const (
	outcomeChanged   = "changed"
	outcomeUnchanged = "unchanged"
	// Newer information is known already, e.g. the carrier was seen after this happened, or a
	// scheduled jump has not departed yet.
	outcomeOutdated = "outdated"
)

const (
	// Journal times a little ahead of the server are clock skew, not information about the
	// future: they are taken as now.
	maxClockSkew = 5 * time.Minute
	// A carrier departs about 15 minutes after the jump is scheduled.
	maxDepartureAhead = time.Hour
)

// journalTime limits a time the client reports to at most ahead past now. A missing time
// means now.
func journalTime(at *time.Time, now time.Time, ahead time.Duration) time.Time {
	if at == nil || at.After(now.Add(ahead)) {
		return now.UTC()
	}
	return at.UTC()
}

func isOutdated(at time.Time, since *time.Time) bool {
	return since != nil && at.Before(*since)
}

// seeLocation records that a journal saw the carrier in system at journal time at, near body
// when the event names one.
func seeLocation(cr *entities.Carrier, at time.Time, system, body string) string {
	if isOutdated(at, cr.LocationSince) {
		return outcomeOutdated
	}
	cr.LocationSince = &at

	switch {
	case !inSystem(cr.CurrentLocation, system):
		moveTo(cr, firstNonEmpty(body, system))
	case body == "" || strings.EqualFold(cr.CurrentLocation, body):
		// A sighting without a body adds nothing to what is known in this system.
		return outcomeUnchanged
	case strings.EqualFold(cr.CurrentLocation, system):
		// Only the system was known: now the body is too. The carrier didn't move.
		cr.CurrentLocation = body
	default:
		// Another body in the same system: the carrier jumped within it.
		moveTo(cr, body)
	}
	return outcomeChanged
}

// inSystem reports whether location (a system or one of its bodies) lies in system. Bodies
// are named after their system ("Sowiio ABC 1"); the few with their own names ("Earth") are
// not recognised and read as another system.
func inSystem(location, system string) bool {
	location, system = strings.ToLower(location), strings.ToLower(system)
	return location == system || strings.HasPrefix(location, system+" ")
}

func moveTo(cr *entities.Carrier, location string) {
	if cr.CurrentLocation != "" {
		cr.LocationHistory = append(cr.LocationHistory, cr.CurrentLocation)
	}
	cr.CurrentLocation = location
}

// seeServices replaces the services with those a docked journal lists at journal time at.
// The journal names station services in lower case ("voucherredemption") and lists many that
// are no carrier service ("dock", "carrierfuel"): those are skipped.
func seeServices(cr *entities.Carrier, at time.Time, stationServices []string) string {
	if isOutdated(at, cr.ServicesSince) {
		return outcomeOutdated
	}
	cr.ServicesSince = &at

	listed := map[string]bool{}
	for _, name := range stationServices {
		if service, ok := serviceByJournalName(name); ok {
			listed[service.Name] = true
		}
	}

	// Keep the order the services had and add new ones after them, in the journal's order.
	next := make([]entities.CarrierService, 0, len(listed))
	for _, service := range cr.Services {
		if listed[service.Name] {
			next = append(next, service)
			delete(listed, service.Name)
		}
	}
	unchanged := len(next) == len(cr.Services) && len(listed) == 0
	for _, name := range stationServices {
		if service, ok := serviceByJournalName(name); ok && listed[service.Name] {
			next = append(next, service)
			delete(listed, service.Name)
		}
	}

	if unchanged {
		return outcomeUnchanged
	}
	cr.Services = next
	return outcomeChanged
}

func serviceByJournalName(name string) (entities.CarrierService, bool) {
	for key, service := range entities.CarrierServices {
		if strings.EqualFold(key, name) {
			return service, true
		}
	}
	return entities.CarrierService{}, false
}

// scheduleJump records a jump to target that departs at departs. The carrier counts as there
// from then on; sightings of where it still is until then don't move it back.
func scheduleJump(cr *entities.Carrier, departs time.Time, target string) string {
	if isOutdated(departs, cr.LocationSince) {
		// The carrier was seen after this jump departed: that sighting is newer.
		return outcomeOutdated
	}
	cr.LocationHistory = append(cr.LocationHistory, cr.CurrentLocation)
	cr.CurrentLocation = target
	cr.LocationSince = &departs
	return outcomeChanged
}

// cancelJump takes back the last scheduled jump. at is when it was cancelled; without it
// (older connectors) the last move is taken back unconditionally, as before.
func cancelJump(cr *entities.Carrier, at *time.Time, now time.Time) string {
	cancelled := now.UTC()
	if at != nil {
		cancelled = journalTime(at, now, maxClockSkew)
		// Only a jump that had not departed when it was cancelled can be cancelled.
		if cr.LocationSince == nil || !cancelled.Before(*cr.LocationSince) {
			return outcomeUnchanged
		}
	}
	if len(cr.LocationHistory) == 0 {
		return outcomeUnchanged
	}
	cr.CurrentLocation = cr.LocationHistory[len(cr.LocationHistory)-1]
	cr.LocationHistory = cr.LocationHistory[:len(cr.LocationHistory)-1]
	cr.LocationSince = &cancelled
	return outcomeChanged
}

// seeMarket replaces the market with what a commander saw when opening it at journal time
// at. Trades commanders made after that and were counted already are lost if this market
// view arrives after them; the next view brings them back.
func seeMarket(cr *entities.Carrier, at time.Time, orders entities.CarrierMarketOrders) string {
	if isOutdated(at, cr.MarketSince) {
		return outcomeOutdated
	}
	outcome := outcomeChanged
	if cr.MarketOrders != nil && slices.Equal(cr.MarketOrders, orders) {
		outcome = outcomeUnchanged
	}
	cr.MarketOrders = orders
	cr.MarketSince = &at
	marketUpdated(cr, at)
	return outcome
}

// tradeAtMarket counts a commander's trade at the carrier's market at journal time at: buying
// lowers what the carrier still sells, selling what it still buys. Trades from before the
// market was last seen are in it already.
func tradeAtMarket(cr *entities.Carrier, at time.Time, commodity string, bought bool, count int64) string {
	if cr.MarketSince == nil {
		return outcomeUnchanged // no market known to adjust
	}
	if !at.After(*cr.MarketSince) {
		return outcomeOutdated
	}
	commodity = strings.ToLower(commodity)
	for i := range cr.MarketOrders {
		order := &cr.MarketOrders[i]
		if order.Commodity != commodity {
			continue
		}
		left := &order.Demand
		if bought {
			left = &order.Stock
		}
		if *left == 0 {
			return outcomeUnchanged
		}
		*left = max(0, *left-count)
		marketUpdated(cr, at)
		return outcomeChanged
	}
	return outcomeUnchanged
}

func marketUpdated(cr *entities.Carrier, at time.Time) {
	if cr.MarketUpdated == nil || at.After(*cr.MarketUpdated) {
		cr.MarketUpdated = &at
	}
}

// journalEdit is a carrier's location and services before an edit on the website.
type journalEdit struct {
	location string
	history  []string
	services []string
}

func journalState(cr *entities.Carrier) journalEdit {
	return journalEdit{location: cr.CurrentLocation, history: slices.Clone(cr.LocationHistory), services: serviceNames(cr)}
}

// stampEdits marks what an edit on the website changed as known from now: journal updates
// from before the edit don't undo it.
func (before journalEdit) stampEdits(cr *entities.Carrier, now time.Time) {
	now = now.UTC()
	if cr.CurrentLocation != before.location || !slices.Equal(cr.LocationHistory, before.history) {
		cr.LocationSince = &now
	}
	after := serviceNames(cr)
	slices.Sort(after)
	previous := slices.Clone(before.services)
	slices.Sort(previous)
	if !slices.Equal(after, previous) {
		cr.ServicesSince = &now
	}
}

func serviceNames(cr *entities.Carrier) []string {
	names := make([]string, 0, len(cr.Services))
	for _, service := range cr.Services {
		names = append(names, service.Name)
	}
	return names
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
