package carrier

import "ruehrstaat-backend/db/entities"

// CanManageCarrier: what is the carrier's own business (its logistics operations, its
// timetable) is managed by its owner or an admin.
func CanManageCarrier(user *entities.User, carrier *entities.Carrier) bool {
	return user != nil && (user.IsAdmin || (carrier.OwnerID != nil && *carrier.OwnerID == user.ID))
}
