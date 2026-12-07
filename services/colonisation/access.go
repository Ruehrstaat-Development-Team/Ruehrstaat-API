package colonisation

import "ruehrstaat-backend/db/entities"

// CanTakePart: projects show every participant's cargo, so only squadron members and staff
// see, create and join them.
func CanTakePart(user *entities.User) bool {
	return user != nil && user.CanSeeMembersContent()
}

// CanEditProject: the creator and staff rename, relink, archive and delete a project.
func CanEditProject(user *entities.User, project *entities.ColonisationProject) bool {
	return user != nil && (user.IsStaff() || project.CreatedByID == user.ID)
}

// CanManageCarrier: a carrier is added to or removed from projects by its owner or an admin;
// the project's creator and staff may remove it too.
func CanManageCarrier(user *entities.User, carrier *entities.Carrier) bool {
	return user != nil && (user.IsAdmin || (carrier.OwnerID != nil && *carrier.OwnerID == user.ID))
}
