package logistics

import (
	"cmp"
	"slices"
	"strconv"
	"time"

	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/services/commodity"
	"ruehrstaat-backend/services/galaxy"
	"ruehrstaat-backend/services/timetable"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// The numbers of an operation, per target commodity:
//   delivered   what the construction site has received, or what was entered by hand
//   on carriers the counted cargo of the operation's carriers
//   in ships    the latest ship cargo of the operation's participants
//   to buy      what is still missing after all three
// A target of "as much as possible" (fill) needs what the carriers still have room for while
// the operation loads; afterwards it is what was loaded. A carrier or commander in two
// operations counts in both.

// Holding is how much of a commodity one carrier or commander has.
type Holding struct {
	ID    uuid.UUID `json:"id"`
	Name  string    `json:"name"`
	Count int64     `json:"count"`
}

type TargetView struct {
	Commodity  string    `json:"commodity"`
	Name       string    `json:"name"`
	Category   string    `json:"category"`
	Required   int64     `json:"required"`
	Fill       bool      `json:"fill"`
	Delivered  int64     `json:"delivered"`
	OnCarriers int64     `json:"onCarriers"`
	InShips    int64     `json:"inShips"`
	ToBuy      int64     `json:"toBuy"`
	Payment    int64     `json:"payment,omitempty"`
	Carriers   []Holding `json:"carriers"`
	Ships      []Holding `json:"ships"`
}

type Totals struct {
	Required   int64 `json:"required"`
	Delivered  int64 `json:"delivered"`
	OnCarriers int64 `json:"onCarriers"`
	InShips    int64 `json:"inShips"`
	ToBuy      int64 `json:"toBuy"`
	// Room the carriers still have for targets of "as much as possible", while loading; nil
	// when the operation has none.
	Room *int64 `json:"room"`
	// A carrier's space for the operation is unknown, so the room is larger than shown.
	RoomUnknown bool `json:"roomUnknown"`
	// Credits the participants' sales at the destination earned.
	Credits int64 `json:"credits"`
}

type OperationRef struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

type UserRef struct {
	ID       uuid.UUID `json:"id"`
	CmdrName string    `json:"cmdrName"`
}

type SiteView struct {
	MarketID    string    `json:"marketId"`
	Name        string    `json:"name"`
	System      string    `json:"system"`
	StationType string    `json:"stationType"`
	Progress    float64   `json:"progress"`
	Complete    bool      `json:"complete"`
	Failed      bool      `json:"failed"`
	SeenAt      time.Time `json:"seenAt"`
}

type ParticipantView struct {
	UserRef
	JoinedAt time.Time `json:"joinedAt"`
	// Journal time of the commander's latest ship cargo; nil when their app never sent one.
	CargoSeenAt     *time.Time     `json:"cargoSeenAt"`
	OtherOperations []OperationRef `json:"otherOperations"`
	// What their app reported selling at the destination: tonnes and credits.
	Sold    int64 `json:"sold"`
	Credits int64 `json:"credits"`
	// Their part in the operation's community goal; nil when their app hasn't reported it.
	Goal *GoalPlayerView `json:"goal"`
}

// GoalView is a community goal as the newest report from a member's app had it.
type GoalView struct {
	ID           int64      `json:"id"`
	Title        string     `json:"title"`
	System       string     `json:"system"`
	Station      string     `json:"station"`
	Expiry       *time.Time `json:"expiry"`
	Complete     bool       `json:"complete"`
	Total        int64      `json:"total"`
	Contributors int64      `json:"contributors"`
	TopTier      string     `json:"topTier"`
	TierReached  string     `json:"tierReached"`
	SeenAt       time.Time  `json:"seenAt"`
}

func NewGoalView(g entities.CommunityGoal) GoalView {
	return GoalView{
		ID: g.ID, Title: g.Title, System: g.System, Station: g.Station, Expiry: g.Expiry, Complete: g.Complete,
		Total: g.Total, Contributors: g.Contributors, TopTier: g.TopTier, TierReached: g.TierReached, SeenAt: g.SeenAt,
	}
}

// GoalPlayerView is a commander's part in a community goal.
type GoalPlayerView struct {
	Contribution int64     `json:"contribution"`
	Percentile   int64     `json:"percentile"`
	TopRankSize  int64     `json:"topRankSize"`
	InTopRank    bool      `json:"inTopRank"`
	Bonus        int64     `json:"bonus"`
	SeenAt       time.Time `json:"seenAt"`
}

// JumpView is a carrier jump that is scheduled and hasn't departed yet.
type JumpView struct {
	From    string    `json:"from"`
	To      string    `json:"to"`
	Departs time.Time `json:"departs"`
}

// OrderView is the carrier's market order for one of the operation's commodities: it sells
// Stock at BuyPrice and buys Demand at SellPrice (the visiting commander's prices).
type OrderView struct {
	Commodity string `json:"commodity"`
	Name      string `json:"name"`
	Stock     int64  `json:"stock"`
	BuyPrice  int64  `json:"buyPrice"`
	Demand    int64  `json:"demand"`
	SellPrice int64  `json:"sellPrice"`
}

type CarrierView struct {
	ID       uuid.UUID `json:"id"`
	Name     string    `json:"name"`
	Callsign string    `json:"callsign"`
	Owner    *UserRef  `json:"owner"`
	AddedAt  time.Time `json:"addedAt"`
	AddedBy  *UserRef  `json:"addedBy"`
	// When the owner last counted the whole hold; without a count only single commodities the
	// owner counted are known.
	CountedAt       *time.Time     `json:"countedAt"`
	Tracked         bool           `json:"tracked"`
	OtherOperations []OperationRef `json:"otherOperations"`

	// Where the carrier is (a body or a system); while a jump is pending, where it still is.
	Location string `json:"location"`
	// Journal time it was seen there or arrived; nil when only typed in on the website.
	LocationSince *time.Time `json:"locationSince"`
	Jump          *JumpView  `json:"jump"`
	AtDestination bool       `json:"atDestination"`
	AtSource      bool       `json:"atSource"`
	DockingAccess string     `json:"dockingAccess"`
	// Its orders for the operation's commodities, as a commander's journal last showed them.
	Orders       []OrderView `json:"orders"`
	MarketSeenAt *time.Time  `json:"marketSeenAt"`
	// Operation cargo on board (t), the space the operation has on the carrier and what is left
	// of it. The space follows the game: the free space carrier management last showed, moved
	// by the trades and transfers since, plus what the operation's buy orders reserve and its
	// cargo. Space and Room are nil while the owner's app never reported the space.
	Cargo int64  `json:"cargo"`
	Space *int64 `json:"space"`
	Room  *int64 `json:"room"`
	// The owner's limit on the space, if any; the space is the smaller of the two.
	SpaceCap *int64 `json:"spaceCap"`
	// Journal time of the carrier management visit the space is counted from.
	SpaceSeenAt *time.Time `json:"spaceSeenAt"`
	// The carrier's timetable for the operation, as the departures board shows it; nil when
	// none is linked (or it was deleted).
	Route *timetable.SummaryView `json:"route"`
}

type PhaseChangeView struct {
	Phase entities.OperationPhase `json:"phase"`
	At    time.Time               `json:"at"`
	By    *UserRef                `json:"by"`
}

type OperationView struct {
	ID            uuid.UUID                 `json:"id"`
	Type          entities.OperationType    `json:"type"`
	Name          string                    `json:"name"`
	System        string                    `json:"system"`
	Station       string                    `json:"station"`
	SourceSystem  string                    `json:"sourceSystem"`
	SourceStation string                    `json:"sourceStation"`
	WindowStart   *time.Time                `json:"windowStart"`
	WindowEnd     *time.Time                `json:"windowEnd"`
	Notes         string                    `json:"notes"`
	Phase         entities.OperationPhase   `json:"phase"`
	Phases        []entities.OperationPhase `json:"phases"`
	History       []PhaseChangeView         `json:"history"`
	Status        entities.OperationStatus  `json:"status"`
	Site          *SiteView                 `json:"site"`
	SiteMarketID  *string                   `json:"siteMarketId"`
	// A community goal operation's goal; nil until one is linked and reported.
	Goal         *GoalView         `json:"goal"`
	GoalID       *int64            `json:"goalId"`
	CreatedBy    *UserRef          `json:"createdBy"`
	CreatedAt    time.Time         `json:"createdAt"`
	UpdatedAt    time.Time         `json:"updatedAt"`
	Targets      []TargetView      `json:"targets"`
	Totals       Totals            `json:"totals"`
	Participants []ParticipantView `json:"participants"`
	Carriers     []CarrierView     `json:"carriers"`
	// For the viewer.
	Joined       bool `json:"joined"`
	CanEdit      bool `json:"canEdit"`
	CanMovePhase bool `json:"canMovePhase"`
	// Whether a sale has shown the destination's market; until then sales match by name.
	DestinationSeen bool `json:"destinationSeen"`
}

// Target is one commodity an operation hauls, from the site or from the list typed in.
type Target struct {
	Commodity string
	Required  int64
	Provided  int64
	Payment   int64
	Fill      bool
	Loaded    *int64
}

// Targets returns what an operation hauls: the linked site's requirements, once someone has
// docked there with the app, otherwise the list entered by hand.
func Targets(site *entities.ConstructionSite, manual []entities.OperationTarget) []Target {
	if site != nil && len(site.Resources) > 0 {
		out := make([]Target, 0, len(site.Resources))
		for _, r := range site.Resources {
			out = append(out, Target{Commodity: r.Commodity, Required: r.Required, Provided: r.Provided, Payment: r.Payment})
		}
		return out
	}
	out := make([]Target, 0, len(manual))
	for _, t := range manual {
		out = append(out, Target{Commodity: t.Commodity, Required: t.Required, Provided: t.Provided, Fill: t.Fill, Loaded: t.Loaded})
	}
	return out
}

// Load builds the operation's page for the viewer.
func Load(tx *gorm.DB, op *entities.LogisticsOperation, viewer *entities.User) (*OperationView, error) {
	views, err := LoadMany(tx, []entities.LogisticsOperation{*op}, viewer)
	if err != nil {
		return nil, err
	}
	return &views[0], nil
}

// saleSum is what one participant sold of one commodity for an operation.
type saleSum struct {
	OperationID uuid.UUID
	UserID      uuid.UUID
	Commodity   string
	Count       int64
	Credits     int64
}

// carrierColumns are what an operation's page shows of a carrier.
var carrierColumns = []string{
	"id", "name", "callsign", "owner_id", "cargo_counted_at", "current_location", "location_history", "location_since", "docking_access", "market_orders", "market_updated",
	"cargo_space", "cargo_used", "cargo_change", "cargo_since", "services_space", "ship_packs_space", "module_packs_space", "cargo_reserved",
}

// LoadMany builds several operations' pages with one query per table.
func LoadMany(tx *gorm.DB, operations []entities.LogisticsOperation, viewer *entities.User) ([]OperationView, error) {
	return loadMany(tx, operations, viewer, time.Now())
}

func loadMany(tx *gorm.DB, operations []entities.LogisticsOperation, viewer *entities.User, now time.Time) ([]OperationView, error) {
	ids := make([]uuid.UUID, 0, len(operations))
	var siteIDs, goalIDs []int64
	for _, op := range operations {
		ids = append(ids, op.ID)
		if op.SiteMarketID != nil {
			siteIDs = append(siteIDs, *op.SiteMarketID)
		}
		if op.GoalID != nil {
			goalIDs = append(goalIDs, *op.GoalID)
		}
	}
	goals := map[int64]entities.CommunityGoal{}
	type playerKey struct {
		goal int64
		user uuid.UUID
	}
	players := map[playerKey]entities.CommunityGoalPlayer{}
	if len(goalIDs) > 0 {
		var rows []entities.CommunityGoal
		if err := tx.Where("id IN ?", goalIDs).Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, g := range rows {
			goals[g.ID] = g
		}
		var parts []entities.CommunityGoalPlayer
		if err := tx.Where("goal_id IN ?", goalIDs).Find(&parts).Error; err != nil {
			return nil, err
		}
		for _, p := range parts {
			players[playerKey{p.GoalID, p.UserID}] = p
		}
	}

	var sites []entities.ConstructionSite
	var manual []entities.OperationTarget
	var participants []entities.OperationParticipant
	var opCarriers []entities.OperationCarrier
	if len(siteIDs) > 0 {
		if err := tx.Where("market_id IN ?", siteIDs).Find(&sites).Error; err != nil {
			return nil, err
		}
	}
	if err := tx.Where("operation_id IN ?", ids).Find(&manual).Error; err != nil {
		return nil, err
	}
	if err := tx.Where("operation_id IN ?", ids).Order("joined_at").Find(&participants).Error; err != nil {
		return nil, err
	}
	if err := tx.Where("operation_id IN ?", ids).Order("added_at").Find(&opCarriers).Error; err != nil {
		return nil, err
	}
	var routeIDs []uuid.UUID
	for _, oc := range opCarriers {
		if oc.RouteID != nil {
			routeIDs = append(routeIDs, *oc.RouteID)
		}
	}
	routes, err := timetable.LoadSummaries(tx, routeIDs, now)
	if err != nil {
		return nil, err
	}
	var sales []saleSum
	if err := tx.Model(&entities.LogisticsSale{}).Select("operation_id, user_id, commodity, SUM(count) AS count, SUM(count * price) AS credits").
		Where("operation_id IN ?", ids).Group("operation_id, user_id, commodity").Scan(&sales).Error; err != nil {
		return nil, err
	}

	var carrierIDs, userIDs []uuid.UUID
	for _, op := range operations {
		userIDs = append(userIDs, op.CreatedByID)
		for _, change := range op.History {
			if change.ByID != nil {
				userIDs = append(userIDs, *change.ByID)
			}
		}
	}
	for _, p := range participants {
		userIDs = append(userIDs, p.UserID)
	}
	for _, c := range opCarriers {
		carrierIDs = append(carrierIDs, c.CarrierID)
		userIDs = append(userIDs, c.AddedByID)
	}

	carriers := map[uuid.UUID]entities.Carrier{}
	cargo := map[uuid.UUID][]entities.CarrierCargo{}
	if len(carrierIDs) > 0 {
		var rows []entities.Carrier
		if err := tx.Select(carrierColumns).Where("id IN ?", carrierIDs).Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, c := range rows {
			carriers[c.ID] = c
			if c.OwnerID != nil {
				userIDs = append(userIDs, *c.OwnerID)
			}
		}
		var cargoRows []entities.CarrierCargo
		if err := tx.Where("carrier_id IN ?", carrierIDs).Find(&cargoRows).Error; err != nil {
			return nil, err
		}
		for _, row := range cargoRows {
			cargo[row.CarrierID] = append(cargo[row.CarrierID], row)
		}
	}

	// Every ship of the participant's commanders: their main one and the other accounts'.
	shipCargo := map[uuid.UUID]shipLoad{}
	if len(participants) > 0 {
		var rows []entities.CommanderCargo
		participantIDs := make([]uuid.UUID, 0, len(participants))
		for _, p := range participants {
			participantIDs = append(participantIDs, p.UserID)
		}
		if err := tx.Where("user_id IN ?", participantIDs).Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			shipCargo[row.UserID] = shipCargo[row.UserID].add(row)
		}
	}

	users, err := loadUsers(tx, userIDs)
	if err != nil {
		return nil, err
	}
	others, err := otherOperations(tx, participants, opCarriers)
	if err != nil {
		return nil, err
	}

	siteByID := map[int64]*entities.ConstructionSite{}
	for i := range sites {
		siteByID[sites[i].MarketID] = &sites[i]
	}

	views := make([]OperationView, 0, len(operations))
	for _, op := range operations {
		var site *entities.ConstructionSite
		if op.SiteMarketID != nil {
			site = siteByID[*op.SiteMarketID]
		}
		v := OperationView{
			ID: op.ID, Type: op.Type, Name: op.Name, System: op.System, Station: op.Station,
			SourceSystem: op.SourceSystem, SourceStation: op.SourceStation, WindowStart: op.WindowStart, WindowEnd: op.WindowEnd,
			Notes: op.Notes, Phase: op.Phase, Phases: op.Type.Phases(), History: []PhaseChangeView{}, Status: op.Status,
			CreatedBy: users.ref(op.CreatedByID), CreatedAt: op.CreatedAt, UpdatedAt: op.UpdatedAt,
			Participants: []ParticipantView{}, Carriers: []CarrierView{},
			CanEdit: CanEditOperation(viewer, &op),
		}
		for _, change := range op.History {
			cv := PhaseChangeView{Phase: change.Phase, At: change.At}
			if change.ByID != nil {
				cv.By = users.ref(*change.ByID)
			}
			v.History = append(v.History, cv)
		}
		if op.SiteMarketID != nil {
			id := strconv.FormatInt(*op.SiteMarketID, 10)
			v.SiteMarketID = &id
		}
		if site != nil {
			v.Site = &SiteView{
				MarketID: strconv.FormatInt(site.MarketID, 10), Name: site.Name, System: site.System, StationType: site.StationType,
				Progress: site.Progress, Complete: site.Complete, Failed: site.Failed, SeenAt: site.SeenAt,
			}
		}

		var mine []entities.OperationTarget
		for _, t := range manual {
			if t.OperationID == op.ID {
				mine = append(mine, t)
			}
		}
		targets := Targets(site, mine)
		commodities := map[string]bool{}
		fills := 0
		for _, t := range targets {
			commodities[t.Commodity] = true
			if t.Fill {
				fills++
			}
		}

		var holding []entities.Carrier
		var owners []uuid.UUID
		var room int64
		roomUnknown := false
		for _, oc := range opCarriers {
			if oc.OperationID != op.ID {
				continue
			}
			c, ok := carriers[oc.CarrierID]
			if !ok {
				continue // deleted carrier
			}
			holding = append(holding, c)
			if c.OwnerID != nil {
				owners = append(owners, *c.OwnerID)
			}
			cv := carrierView(c, oc, cargo[c.ID], commodities, &op, users, now)
			if oc.RouteID != nil {
				if row, ok := routes[*oc.RouteID]; ok {
					cv.Route = &row
				}
			}
			cv.OtherOperations = others.carriers[c.ID].without(op.ID)
			if cv.Room != nil {
				room += *cv.Room
			} else {
				roomUnknown = true
			}
			v.Carriers = append(v.Carriers, cv)
		}
		v.CanMovePhase = CanMovePhase(viewer, &op, owners)
		v.DestinationSeen = op.DestinationMarketID != nil
		v.GoalID = op.GoalID
		if op.GoalID != nil {
			if g, ok := goals[*op.GoalID]; ok {
				gv := NewGoalView(g)
				v.Goal = &gv
			}
		}

		// Sales count for the types that sell; a type changed since keeps them stored.
		sold := map[string]int64{}
		type earned struct{ sold, credits int64 }
		byUser := map[uuid.UUID]earned{}
		if op.Type.Sells() {
			for _, sale := range sales {
				if sale.OperationID != op.ID {
					continue
				}
				sold[sale.Commodity] += sale.Count
				e := byUser[sale.UserID]
				e.sold += sale.Count
				e.credits += sale.Credits
				byUser[sale.UserID] = e
				v.Totals.Credits += sale.Credits
			}
		}

		var hauling []entities.OperationParticipant
		for _, part := range participants {
			if part.OperationID != op.ID {
				continue
			}
			hauling = append(hauling, part)
			pv := ParticipantView{JoinedAt: part.JoinedAt, OtherOperations: others.users[part.UserID].without(op.ID)}
			if ref := users.ref(part.UserID); ref != nil {
				pv.UserRef = *ref
			} else {
				pv.UserRef = UserRef{ID: part.UserID}
			}
			if sc, ok := shipCargo[part.UserID]; ok {
				seen := sc.seenAt
				pv.CargoSeenAt = &seen
			}
			pv.Sold, pv.Credits = byUser[part.UserID].sold, byUser[part.UserID].credits
			if op.GoalID != nil {
				if p, ok := players[playerKey{*op.GoalID, part.UserID}]; ok {
					pv.Goal = &GoalPlayerView{
						Contribution: p.Contribution, Percentile: p.Percentile, TopRankSize: p.TopRankSize, InTopRank: p.InTopRank, Bonus: p.Bonus, SeenAt: p.SeenAt,
					}
				}
			}
			v.Participants = append(v.Participants, pv)
			if viewer != nil && part.UserID == viewer.ID {
				v.Joined = true
			}
		}

		// Room only counts while the operation still loads.
		loading := op.Phase.Loads()
		if fills > 0 {
			shown := int64(0)
			if loading {
				shown = room
				v.Totals.RoomUnknown = roomUnknown
			}
			v.Totals.Room = &shown
		}

		v.Targets = make([]TargetView, 0, len(targets))
		for _, t := range targets {
			tv := TargetView{
				Commodity: t.Commodity, Name: t.Commodity, Required: t.Required, Fill: t.Fill, Delivered: t.Provided + sold[t.Commodity], Payment: t.Payment,
				Carriers: []Holding{}, Ships: []Holding{},
			}
			if known, ok := commodity.Lookup(t.Commodity); ok {
				tv.Name, tv.Category = known.Name, known.Category
			}
			for _, c := range holding {
				for _, row := range cargo[c.ID] {
					if row.Commodity == t.Commodity && row.Count > 0 {
						tv.OnCarriers += row.Count
						tv.Carriers = append(tv.Carriers, Holding{ID: c.ID, Name: c.Name, Count: row.Count})
					}
				}
			}
			for _, part := range hauling {
				if count := shipCargo[part.UserID].count(t.Commodity); count > 0 {
					tv.InShips += count
					name := ""
					if ref := users.ref(part.UserID); ref != nil {
						name = ref.CmdrName
					}
					tv.Ships = append(tv.Ships, Holding{ID: part.UserID, Name: name, Count: count})
				}
			}
			have := tv.Delivered + tv.OnCarriers + tv.InShips
			switch {
			case !t.Fill:
				tv.ToBuy = max(0, tv.Required-have)
			case loading:
				// As much as fits: one fill commodity takes all the room; several share it,
				// shown once in the totals.
				tv.Required = have
				if fills == 1 {
					tv.Required += room
					tv.ToBuy = room
				}
			default:
				tv.Required = have
				if t.Loaded != nil {
					tv.Required = max(*t.Loaded, have)
				}
			}
			slices.SortFunc(tv.Carriers, byCount)
			slices.SortFunc(tv.Ships, byCount)

			v.Totals.Required += tv.Required
			v.Totals.Delivered += tv.Delivered
			v.Totals.OnCarriers += tv.OnCarriers
			v.Totals.InShips += tv.InShips
			v.Totals.ToBuy += tv.ToBuy
			v.Targets = append(v.Targets, tv)
		}
		if fills > 1 && loading {
			// The shared room is still to load, though no single commodity owns it.
			v.Totals.Required += room
			v.Totals.ToBuy += room
		}
		views = append(views, v)
	}
	return views, nil
}

// carrierView is one carrier as an operation's page shows it: where it is, whether it is about
// to jump, its orders for the operation's commodities and how much of its space is left.
func carrierView(c entities.Carrier, oc entities.OperationCarrier, cargo []entities.CarrierCargo, commodities map[string]bool, op *entities.LogisticsOperation, users userNames, now time.Time) CarrierView {
	cv := CarrierView{
		ID: c.ID, Name: c.Name, Callsign: c.Callsign, AddedAt: oc.AddedAt, AddedBy: users.ref(oc.AddedByID),
		CountedAt: c.CargoCountedAt, Tracked: c.CargoCountedAt != nil || len(cargo) > 0,
		Location: c.CurrentLocation, LocationSince: c.LocationSince, DockingAccess: string(c.DockingAccess),
		Orders: []OrderView{}, MarketSeenAt: c.MarketUpdated, OtherOperations: []OperationRef{},
	}
	if c.OwnerID != nil {
		cv.Owner = users.ref(*c.OwnerID)
	}
	// A scheduled jump moves the location to the target at once; until it departs the carrier
	// is still where the history says.
	if c.LocationSince != nil && c.LocationSince.After(now) {
		from := ""
		if n := len(c.LocationHistory); n > 0 {
			from = c.LocationHistory[n-1]
		}
		cv.Jump = &JumpView{From: from, To: c.CurrentLocation, Departs: *c.LocationSince}
		cv.Location = from
		cv.LocationSince = nil
	}
	cv.AtDestination = galaxy.InSystem(cv.Location, op.System)
	cv.AtSource = galaxy.InSystem(cv.Location, op.SourceSystem)

	for _, order := range c.MarketOrders {
		if !commodities[order.Commodity] || (order.Stock == 0 && order.Demand == 0) {
			continue
		}
		name := order.Name
		if known, ok := commodity.Lookup(order.Commodity); ok {
			name = known.Name
		}
		cv.Orders = append(cv.Orders, OrderView{
			Commodity: order.Commodity, Name: name, Stock: order.Stock, BuyPrice: order.BuyPrice, Demand: order.Demand, SellPrice: order.SellPrice,
		})
	}

	for _, row := range cargo {
		if commodities[row.Commodity] {
			cv.Cargo += row.Count
		}
	}
	cv.SpaceCap, cv.SpaceSeenAt = oc.Space, c.CargoSince
	var space *int64
	if room := operationRoom(c, commodities); room != nil {
		live := *room + cv.Cargo
		if oc.Space != nil {
			live = min(live, *oc.Space)
		}
		space = &live
	} else if oc.Space != nil {
		limit := *oc.Space
		space = &limit
	}
	if space != nil {
		room := max(0, *space-cv.Cargo)
		cv.Space, cv.Room = space, &room
	}
	return cv
}

// operationRoom is how much more of the operation's commodities a carrier can take now: the
// space carrier management showed free at the owner's last visit, less what trades and
// transfers stored since, plus the space the carrier's buy orders for those commodities
// reserve for them. nil until the owner's app reported the space.
func operationRoom(c entities.Carrier, commodities map[string]bool) *int64 {
	if c.CargoSince == nil || c.CargoSpace <= 0 {
		return nil
	}
	used := int64(max(0, c.CargoUsed+c.CargoChange))
	for _, part := range []*int{c.ServicesSpace, c.ShipPacksSpace, c.ModulePacksSpace} {
		if part != nil {
			used += int64(*part)
		}
	}
	// Buy orders reserve space. Trades after the market was seen lower its orders, so they are
	// current unless the owner changed them since; then the reserve from the visit counts.
	var reserved, ours int64
	for _, order := range c.MarketOrders {
		reserved += order.Demand
		if commodities[order.Commodity] {
			ours += order.Demand
		}
	}
	if c.CargoReserved != nil && (c.MarketUpdated == nil || c.MarketUpdated.Before(*c.CargoSince)) {
		reserved = int64(*c.CargoReserved)
		ours = min(ours, reserved)
	}
	room := max(0, int64(c.CargoSpace)-used-reserved) + ours
	return &room
}

func byCount(a, b Holding) int {
	return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Name, b.Name))
}

type userNames map[uuid.UUID]string

func (u userNames) ref(id uuid.UUID) *UserRef {
	name, ok := u[id]
	if !ok {
		return nil
	}
	return &UserRef{ID: id, CmdrName: name}
}

func loadUsers(tx *gorm.DB, ids []uuid.UUID) (userNames, error) {
	names := userNames{}
	if len(ids) == 0 {
		return names, nil
	}
	var rows []struct {
		ID       uuid.UUID
		CmdrName string
	}
	if err := tx.Model(&entities.User{}).Select("id", "cmdr_name").Where("id IN ?", ids).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		names[r.ID] = r.CmdrName
	}
	return names, nil
}

type operationRefs []OperationRef

func (r operationRefs) without(id uuid.UUID) []OperationRef {
	out := []OperationRef{}
	for _, ref := range r {
		if ref.ID != id {
			out = append(out, ref)
		}
	}
	return out
}

type membership struct {
	carriers map[uuid.UUID]operationRefs
	users    map[uuid.UUID]operationRefs
}

// otherOperations finds the running operations (active and not done) the given carriers and
// commanders are also in.
func otherOperations(tx *gorm.DB, participants []entities.OperationParticipant, carriers []entities.OperationCarrier) (membership, error) {
	m := membership{carriers: map[uuid.UUID]operationRefs{}, users: map[uuid.UUID]operationRefs{}}
	var userIDs, carrierIDs []uuid.UUID
	for _, p := range participants {
		userIDs = append(userIDs, p.UserID)
	}
	for _, c := range carriers {
		carrierIDs = append(carrierIDs, c.CarrierID)
	}
	if len(userIDs) == 0 && len(carrierIDs) == 0 {
		return m, nil
	}
	var operations []entities.LogisticsOperation
	if err := tx.Select("id", "name").Where("status = ? AND phase <> ?", entities.OperationActive, entities.PhaseDone).Find(&operations).Error; err != nil {
		return m, err
	}
	names := map[uuid.UUID]string{}
	for _, op := range operations {
		names[op.ID] = op.Name
	}
	if len(userIDs) > 0 {
		var rows []entities.OperationParticipant
		if err := tx.Where("user_id IN ?", userIDs).Find(&rows).Error; err != nil {
			return m, err
		}
		for _, r := range rows {
			if name, ok := names[r.OperationID]; ok {
				m.users[r.UserID] = append(m.users[r.UserID], OperationRef{ID: r.OperationID, Name: name})
			}
		}
	}
	if len(carrierIDs) > 0 {
		var rows []entities.OperationCarrier
		if err := tx.Where("carrier_id IN ?", carrierIDs).Find(&rows).Error; err != nil {
			return m, err
		}
		for _, r := range rows {
			if name, ok := names[r.OperationID]; ok {
				m.carriers[r.CarrierID] = append(m.carriers[r.CarrierID], OperationRef{ID: r.OperationID, Name: name})
			}
		}
	}
	return m, nil
}

// shipLoad is what a participant's ships carry together, one ship per commander they fly.
type shipLoad struct {
	ships  []entities.CommanderCargo
	seenAt time.Time // the latest Cargo.json among them
}

func (l shipLoad) add(cargo entities.CommanderCargo) shipLoad {
	l.ships = append(l.ships, cargo)
	if cargo.SeenAt.After(l.seenAt) {
		l.seenAt = cargo.SeenAt
	}
	return l
}

// count is how much of a commodity the ships hold together.
func (l shipLoad) count(commodity string) int64 {
	var total int64
	for _, ship := range l.ships {
		for _, item := range ship.Items {
			if item.Commodity == commodity && item.Count > 0 {
				total += item.Count
			}
		}
	}
	return total
}
