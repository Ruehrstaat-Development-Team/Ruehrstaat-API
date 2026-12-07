package colonisation

import (
	"cmp"
	"slices"
	"strconv"
	"time"

	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/services/commodity"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// The numbers of a project, per required commodity:
//   handed in   what the construction site has received (or what was entered by hand)
//   on carriers the counted cargo of the project's carriers
//   in ships    the latest ship cargo of the project's participants
//   to buy      what is still missing after all three
// A carrier or commander in two projects counts in both.

// Holding is how much of a commodity one carrier or commander has.
type Holding struct {
	ID    uuid.UUID `json:"id"`
	Name  string    `json:"name"`
	Count int64     `json:"count"`
}

type ResourceView struct {
	Commodity  string    `json:"commodity"`
	Name       string    `json:"name"`
	Category   string    `json:"category"`
	Required   int64     `json:"required"`
	Provided   int64     `json:"provided"`
	OnCarriers int64     `json:"onCarriers"`
	InShips    int64     `json:"inShips"`
	ToBuy      int64     `json:"toBuy"`
	Payment    int64     `json:"payment,omitempty"`
	Carriers   []Holding `json:"carriers"`
	Ships      []Holding `json:"ships"`
}

type Totals struct {
	Required   int64 `json:"required"`
	Provided   int64 `json:"provided"`
	OnCarriers int64 `json:"onCarriers"`
	InShips    int64 `json:"inShips"`
	ToBuy      int64 `json:"toBuy"`
}

type ProjectRef struct {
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
	CargoSeenAt   *time.Time   `json:"cargoSeenAt"`
	OtherProjects []ProjectRef `json:"otherProjects"`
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
	CountedAt     *time.Time   `json:"countedAt"`
	Tracked       bool         `json:"tracked"`
	OtherProjects []ProjectRef `json:"otherProjects"`
}

type ProjectView struct {
	ID           uuid.UUID                          `json:"id"`
	Name         string                             `json:"name"`
	System       string                             `json:"system"`
	Status       entities.ColonisationProjectStatus `json:"status"`
	Site         *SiteView                          `json:"site"`
	SiteMarketID *string                            `json:"siteMarketId"`
	CreatedBy    *UserRef                           `json:"createdBy"`
	CreatedAt    time.Time                          `json:"createdAt"`
	UpdatedAt    time.Time                          `json:"updatedAt"`
	Resources    []ResourceView                     `json:"resources"`
	Totals       Totals                             `json:"totals"`
	Participants []ParticipantView                  `json:"participants"`
	Carriers     []CarrierView                      `json:"carriers"`
	// For the viewer.
	Joined  bool `json:"joined"`
	CanEdit bool `json:"canEdit"`
}

// Requirements returns what a project needs: the linked site's, once someone has docked
// there with the app, otherwise the list entered by hand.
func Requirements(site *entities.ConstructionSite, manual []entities.ColonisationProjectResource) entities.ConstructionResources {
	if site != nil && len(site.Resources) > 0 {
		return site.Resources
	}
	out := make(entities.ConstructionResources, 0, len(manual))
	for _, r := range manual {
		out = append(out, entities.ConstructionResource{Commodity: r.Commodity, Required: r.Required, Provided: r.Provided})
	}
	return out
}

// Load builds the project's page for the viewer.
func Load(tx *gorm.DB, project *entities.ColonisationProject, viewer *entities.User) (*ProjectView, error) {
	views, err := LoadMany(tx, []entities.ColonisationProject{*project}, viewer)
	if err != nil {
		return nil, err
	}
	return &views[0], nil
}

// LoadMany builds several projects' pages with one query per table.
func LoadMany(tx *gorm.DB, projects []entities.ColonisationProject, viewer *entities.User) ([]ProjectView, error) {
	ids := make([]uuid.UUID, 0, len(projects))
	var siteIDs []int64
	for _, p := range projects {
		ids = append(ids, p.ID)
		if p.SiteMarketID != nil {
			siteIDs = append(siteIDs, *p.SiteMarketID)
		}
	}

	var sites []entities.ConstructionSite
	var manual []entities.ColonisationProjectResource
	var participants []entities.ColonisationParticipant
	var projectCarriers []entities.ColonisationProjectCarrier
	if len(siteIDs) > 0 {
		if err := tx.Where("market_id IN ?", siteIDs).Find(&sites).Error; err != nil {
			return nil, err
		}
	}
	if err := tx.Where("project_id IN ?", ids).Find(&manual).Error; err != nil {
		return nil, err
	}
	if err := tx.Where("project_id IN ?", ids).Order("joined_at").Find(&participants).Error; err != nil {
		return nil, err
	}
	if err := tx.Where("project_id IN ?", ids).Order("added_at").Find(&projectCarriers).Error; err != nil {
		return nil, err
	}

	var carrierIDs, userIDs []uuid.UUID
	for _, p := range projects {
		userIDs = append(userIDs, p.CreatedByID)
	}
	for _, p := range participants {
		userIDs = append(userIDs, p.UserID)
	}
	for _, c := range projectCarriers {
		carrierIDs = append(carrierIDs, c.CarrierID)
		userIDs = append(userIDs, c.AddedByID)
	}

	carriers := map[uuid.UUID]entities.Carrier{}
	cargo := map[uuid.UUID][]entities.CarrierCargo{}
	if len(carrierIDs) > 0 {
		var rows []entities.Carrier
		if err := tx.Select("id", "name", "callsign", "owner_id", "cargo_counted_at").Where("id IN ?", carrierIDs).Find(&rows).Error; err != nil {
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

	shipCargo := map[uuid.UUID]entities.CommanderCargo{}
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
			shipCargo[row.UserID] = row
		}
	}

	users, err := loadUsers(tx, userIDs)
	if err != nil {
		return nil, err
	}
	others, err := otherProjects(tx, participants, projectCarriers)
	if err != nil {
		return nil, err
	}

	siteByID := map[int64]*entities.ConstructionSite{}
	for i := range sites {
		siteByID[sites[i].MarketID] = &sites[i]
	}

	views := make([]ProjectView, 0, len(projects))
	for _, p := range projects {
		var site *entities.ConstructionSite
		if p.SiteMarketID != nil {
			site = siteByID[*p.SiteMarketID]
		}
		v := ProjectView{
			ID: p.ID, Name: p.Name, System: p.System, Status: p.Status,
			CreatedBy: users.ref(p.CreatedByID), CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
			Participants: []ParticipantView{}, Carriers: []CarrierView{},
			CanEdit: CanEditProject(viewer, &p),
		}
		if p.SiteMarketID != nil {
			id := strconv.FormatInt(*p.SiteMarketID, 10)
			v.SiteMarketID = &id
		}
		if site != nil {
			v.Site = &SiteView{
				MarketID: strconv.FormatInt(site.MarketID, 10), Name: site.Name, System: site.System, StationType: site.StationType,
				Progress: site.Progress, Complete: site.Complete, Failed: site.Failed, SeenAt: site.SeenAt,
			}
		}

		var mine []entities.ColonisationProjectResource
		for _, r := range manual {
			if r.ProjectID == p.ID {
				mine = append(mine, r)
			}
		}
		requirements := Requirements(site, mine)

		var holdingCarriers []entities.Carrier
		for _, pc := range projectCarriers {
			if pc.ProjectID != p.ID {
				continue
			}
			c, ok := carriers[pc.CarrierID]
			if !ok {
				continue // deleted carrier
			}
			holdingCarriers = append(holdingCarriers, c)
			cv := CarrierView{
				ID: c.ID, Name: c.Name, Callsign: c.Callsign, AddedAt: pc.AddedAt, AddedBy: users.ref(pc.AddedByID),
				CountedAt: c.CargoCountedAt, Tracked: c.CargoCountedAt != nil || len(cargo[c.ID]) > 0,
				OtherProjects: others.carriers[c.ID].without(p.ID),
			}
			if c.OwnerID != nil {
				cv.Owner = users.ref(*c.OwnerID)
			}
			v.Carriers = append(v.Carriers, cv)
		}

		var holdingUsers []entities.ColonisationParticipant
		for _, part := range participants {
			if part.ProjectID != p.ID {
				continue
			}
			holdingUsers = append(holdingUsers, part)
			pv := ParticipantView{JoinedAt: part.JoinedAt, OtherProjects: others.users[part.UserID].without(p.ID)}
			if ref := users.ref(part.UserID); ref != nil {
				pv.UserRef = *ref
			} else {
				pv.UserRef = UserRef{ID: part.UserID}
			}
			if sc, ok := shipCargo[part.UserID]; ok {
				seen := sc.SeenAt
				pv.CargoSeenAt = &seen
			}
			v.Participants = append(v.Participants, pv)
			if viewer != nil && part.UserID == viewer.ID {
				v.Joined = true
			}
		}

		v.Resources = make([]ResourceView, 0, len(requirements))
		for _, req := range requirements {
			rv := ResourceView{
				Commodity: req.Commodity, Name: req.Commodity, Required: req.Required, Provided: req.Provided, Payment: req.Payment,
				Carriers: []Holding{}, Ships: []Holding{},
			}
			if known, ok := commodity.Lookup(req.Commodity); ok {
				rv.Name, rv.Category = known.Name, known.Category
			}
			for _, c := range holdingCarriers {
				for _, row := range cargo[c.ID] {
					if row.Commodity == req.Commodity && row.Count > 0 {
						rv.OnCarriers += row.Count
						rv.Carriers = append(rv.Carriers, Holding{ID: c.ID, Name: c.Name, Count: row.Count})
					}
				}
			}
			for _, part := range holdingUsers {
				for _, item := range shipCargo[part.UserID].Items {
					if item.Commodity == req.Commodity && item.Count > 0 {
						rv.InShips += item.Count
						name := ""
						if ref := users.ref(part.UserID); ref != nil {
							name = ref.CmdrName
						}
						rv.Ships = append(rv.Ships, Holding{ID: part.UserID, Name: name, Count: item.Count})
					}
				}
			}
			rv.ToBuy = max(0, rv.Required-rv.Provided-rv.OnCarriers-rv.InShips)
			slices.SortFunc(rv.Carriers, byCount)
			slices.SortFunc(rv.Ships, byCount)

			v.Totals.Required += rv.Required
			v.Totals.Provided += rv.Provided
			v.Totals.OnCarriers += rv.OnCarriers
			v.Totals.InShips += rv.InShips
			v.Totals.ToBuy += rv.ToBuy
			v.Resources = append(v.Resources, rv)
		}
		views = append(views, v)
	}
	return views, nil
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

type projectRefs []ProjectRef

func (r projectRefs) without(id uuid.UUID) []ProjectRef {
	out := []ProjectRef{}
	for _, ref := range r {
		if ref.ID != id {
			out = append(out, ref)
		}
	}
	return out
}

type membership struct {
	carriers map[uuid.UUID]projectRefs
	users    map[uuid.UUID]projectRefs
}

// otherProjects finds the active projects the given carriers and commanders are also in.
func otherProjects(tx *gorm.DB, participants []entities.ColonisationParticipant, carriers []entities.ColonisationProjectCarrier) (membership, error) {
	m := membership{carriers: map[uuid.UUID]projectRefs{}, users: map[uuid.UUID]projectRefs{}}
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
	var projects []entities.ColonisationProject
	if err := tx.Select("id", "name").Where("status = ?", entities.ColonisationProjectActive).Find(&projects).Error; err != nil {
		return m, err
	}
	names := map[uuid.UUID]string{}
	for _, p := range projects {
		names[p.ID] = p.Name
	}
	if len(userIDs) > 0 {
		var rows []entities.ColonisationParticipant
		if err := tx.Where("user_id IN ?", userIDs).Find(&rows).Error; err != nil {
			return m, err
		}
		for _, r := range rows {
			if name, ok := names[r.ProjectID]; ok {
				m.users[r.UserID] = append(m.users[r.UserID], ProjectRef{ID: r.ProjectID, Name: name})
			}
		}
	}
	if len(carrierIDs) > 0 {
		var rows []entities.ColonisationProjectCarrier
		if err := tx.Where("carrier_id IN ?", carrierIDs).Find(&rows).Error; err != nil {
			return m, err
		}
		for _, r := range rows {
			if name, ok := names[r.ProjectID]; ok {
				m.carriers[r.CarrierID] = append(m.carriers[r.CarrierID], ProjectRef{ID: r.ProjectID, Name: name})
			}
		}
	}
	return m, nil
}
