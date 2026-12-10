package timetable

import (
	"slices"
	"time"

	"ruehrstaat-backend/db/entities"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Notice codes. The API sets and clears the automatic ones; owners pick theirs from the rest.
const (
	// A jump on the route counted down well past the base: the game is busy.
	CodeServerLoad = "server-load"
	// The owner cancelled a jump.
	CodeJumpCancelled = "jump-cancelled"
	// The next jump wasn't plotted when it should have been.
	CodeLatePlot = "late-plot"
	// The carrier jumps to a system that isn't on the route.
	CodeOffRoute = "off-route"

	CodeWaitingCargo      = "waiting-cargo"
	CodeLoadingTritium    = "loading-tritium"
	CodeCommanderAway     = "commander-away"
	CodeServerMaintenance = "server-maintenance"
	CodeRouteChange       = "route-change"
	CodeOther             = "other"
)

// OwnerCodes are the notices an owner may add.
var OwnerCodes = []string{CodeWaitingCargo, CodeLoadingTritium, CodeCommanderAway, CodeServerMaintenance, CodeRouteChange, CodeOther}

// MaxNoticeText is the length of an owner's free text.
const MaxNoticeText = 140

// setAutoNotice makes sure an automatic notice with code is active, at position with text.
// It reports whether anything changed.
func setAutoNotice(tx *gorm.DB, routeID uuid.UUID, code string, position int, text string, now time.Time) (bool, error) {
	var existing []entities.CarrierRouteNotice
	if err := tx.Where("route_id = ? AND kind = ? AND code = ? AND active = ?", routeID, entities.NoticeAuto, code, true).Find(&existing).Error; err != nil {
		return false, err
	}
	if len(existing) > 0 {
		n := existing[0]
		if n.Position == position && n.Text == text {
			return false, nil
		}
		return true, tx.Model(&entities.CarrierRouteNotice{}).Where("id = ?", n.ID).
			Updates(map[string]any{"position": position, "text": text}).Error
	}
	return true, tx.Create(&entities.CarrierRouteNotice{
		ID: uuid.New(), RouteID: routeID, Position: position, Kind: entities.NoticeAuto, Code: code, Text: text, Active: true, CreatedAt: now.UTC(),
	}).Error
}

// clearAutoNotices ends the route's active automatic notices with these codes.
func clearAutoNotices(tx *gorm.DB, routeID uuid.UUID, now time.Time, codes ...string) (bool, error) {
	res := tx.Model(&entities.CarrierRouteNotice{}).
		Where("route_id = ? AND kind = ? AND active = ? AND code IN ?", routeID, entities.NoticeAuto, true, codes).
		Updates(map[string]any{"active": false, "cleared_at": now.UTC()})
	return res.RowsAffected > 0, res.Error
}

// AddOwnerNotice adds an owner's notice at position.
func AddOwnerNotice(tx *gorm.DB, routeID uuid.UUID, code, text string, position int, by uuid.UUID, now time.Time) (*entities.CarrierRouteNotice, error) {
	if !slices.Contains(OwnerCodes, code) {
		return nil, ErrInvalidNotice.Error()
	}
	if code != CodeOther {
		text = ""
	}
	notice := &entities.CarrierRouteNotice{
		ID: uuid.New(), RouteID: routeID, Position: position, Kind: entities.NoticeOwner, Code: code, Text: text,
		Active: true, CreatedByID: &by, CreatedAt: now.UTC(),
	}
	return notice, tx.Create(notice).Error
}

// ClearNotice ends one of the route's notices, automatic or the owner's.
func ClearNotice(tx *gorm.DB, routeID, noticeID uuid.UUID, now time.Time) (bool, error) {
	res := tx.Model(&entities.CarrierRouteNotice{}).Where("id = ? AND route_id = ? AND active = ?", noticeID, routeID, true).
		Updates(map[string]any{"active": false, "cleared_at": now.UTC()})
	return res.RowsAffected > 0, res.Error
}

// activeNotices lists the active notices of these routes, oldest first.
func activeNotices(tx *gorm.DB, routeIDs ...uuid.UUID) (map[uuid.UUID][]entities.CarrierRouteNotice, error) {
	out := map[uuid.UUID][]entities.CarrierRouteNotice{}
	if len(routeIDs) == 0 {
		return out, nil
	}
	var notices []entities.CarrierRouteNotice
	if err := tx.Where("route_id IN ? AND active = ?", routeIDs, true).Order("created_at ASC").Find(&notices).Error; err != nil {
		return nil, err
	}
	for _, n := range notices {
		out[n.RouteID] = append(out[n.RouteID], n)
	}
	return out, nil
}
