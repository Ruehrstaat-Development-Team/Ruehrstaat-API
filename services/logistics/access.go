package logistics

import (
	"ruehrstaat-backend/db/entities"

	"github.com/google/uuid"
)

// CanTakePart: operations show every participant's cargo, so only squadron members and staff
// see, create and join them.
func CanTakePart(user *entities.User) bool {
	return user != nil && user.CanSeeMembersContent()
}

// CanEditOperation: the creator and staff rename, retarget, archive and delete an operation.
func CanEditOperation(user *entities.User, op *entities.LogisticsOperation) bool {
	return user != nil && (user.IsStaff() || op.CreatedByID == user.ID)
}

// CanMovePhase: besides those who edit it, the owners of the operation's carriers move an
// operation on: they are the ones who jump and set the orders. carrierOwners are the owners of
// the carriers in the operation.
func CanMovePhase(user *entities.User, op *entities.LogisticsOperation, carrierOwners []uuid.UUID) bool {
	if CanEditOperation(user, op) {
		return true
	}
	if user == nil {
		return false
	}
	for _, owner := range carrierOwners {
		if owner == user.ID {
			return true
		}
	}
	return false
}

// CanManageCarrier: a carrier is added to or removed from operations, and its space set, by
// its owner or an admin; the operation's creator and staff may remove it too.
func CanManageCarrier(user *entities.User, carrier *entities.Carrier) bool {
	return user != nil && (user.IsAdmin || (carrier.OwnerID != nil && *carrier.OwnerID == user.ID))
}
