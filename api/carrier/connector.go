package carrier

import (
	"ruehrstaat-backend/api/dtoerr"
	"ruehrstaat-backend/auth"
	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"
	"ruehrstaat-backend/services/carrier"

	"github.com/gin-gonic/gin"
)

const (
	CarrierJumpTypePlotted   = "jump"
	CarrierJumpTypeCancelled = "cancel"
)

type carrierJumpDto struct {
	MarketID string `json:"marketId" binding:"required"`
	Type     string `json:"type" binding:"required"`
	Body     string `json:"body"`
}

func carrierJump(c *gin.Context) {
	// check dto
	dto := carrierJumpDto{}
	if err := c.ShouldBindJSON(&dto); err != nil {
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}

	// check if type is valid
	if dto.Type != CarrierJumpTypePlotted && dto.Type != CarrierJumpTypeCancelled {
		errors.ReturnWithError(c, carrier.ErrBadRequest)
		return
	}

	cr, ok := connectorCarrier(c, dto.MarketID)
	if !ok {
		return
	}

	// if type "jump" -> append currentLocation to LocationHistory and set CurrentLocation to new location else if type "cancel" -> remove last entry from LocationHistory and set CurrentLocation to last entry
	if dto.Type == CarrierJumpTypePlotted {
		// check if body is set
		if dto.Body == "" {
			errors.ReturnWithError(c, dtoerr.InvalidDTO)
			return
		}

		cr.LocationHistory = append(cr.LocationHistory, cr.CurrentLocation)
		cr.CurrentLocation = dto.Body
	} else if dto.Type == CarrierJumpTypeCancelled {
		if len(cr.LocationHistory) > 0 {
			cr.CurrentLocation = cr.LocationHistory[len(cr.LocationHistory)-1]
			cr.LocationHistory = cr.LocationHistory[:len(cr.LocationHistory)-1]
		}
	}

	// update carrier
	if res := db.DB.Save(cr); res.Error != nil {
		c.Error(res.Error)
		errors.ReturnWithError(c, carrier.ErrInternalServerError)
		return
	}

	c.JSON(200, gin.H{"success": true})
}

type carrierDockingAccessDto struct {
	MarketID string `json:"marketId" binding:"required"`
	Access   string `json:"access" binding:"required"`
	// Optional: left unchanged when missing (older connectors don't send it).
	AllowNotorious *bool `json:"allowNotorious"`
}

func updateCarrierDockingAccess(c *gin.Context) {
	// check dto
	dto := carrierDockingAccessDto{}
	if err := c.ShouldBindJSON(&dto); err != nil {
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}

	cr, ok := connectorCarrier(c, dto.MarketID)
	if !ok {
		return
	}

	// update carrier
	err := cr.SetDockingAccess(dto.Access)
	if err != nil {
		errors.ReturnWithError(c, err)
		return
	}
	if dto.AllowNotorious != nil {
		cr.AllowNotorious = *dto.AllowNotorious
	}

	if res := db.DB.Save(cr); res.Error != nil {
		c.Error(res.Error)
		errors.ReturnWithError(c, carrier.ErrInternalServerError)
		return
	}

	c.JSON(200, gin.H{"success": true})
}

type carrierServiceDto struct {
	MarketID  string `json:"marketId" binding:"required"`
	Operation string `json:"operation" binding:"required"` // can be "activate", "deactivate", "pause" or "resume"
	Service   string `json:"service" binding:"required"`   // ED Journal name of the service
}

func updateCarrierService(c *gin.Context) {
	// check dto
	dto := carrierServiceDto{}
	if err := c.ShouldBindJSON(&dto); err != nil {
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}

	cr, ok := connectorCarrier(c, dto.MarketID)
	if !ok {
		return
	}

	// update carrier
	service, exists := entities.CarrierServices[dto.Service]
	if !exists {
		errors.ReturnWithError(c, carrier.ErrBadRequest)
		return
	}

	switch dto.Operation {
	case "activate", "resume":
		cr.AddService(service)
	case "deactivate", "pause":
		cr.RemoveService(service)
	default:
		errors.ReturnWithError(c, carrier.ErrBadRequest)
		return
	}

	if res := db.DB.Save(cr); res.Error != nil {
		c.Error(res.Error)
		errors.ReturnWithError(c, carrier.ErrInternalServerError)
		return
	}

	c.JSON(200, gin.H{"success": true})
}

// connectorCarrier loads the carrier a connector write targets and checks that the caller may
// write it. On failure the error response is already written.
func connectorCarrier(c *gin.Context, marketID string) (*entities.Carrier, bool) {
	user := c.MustGet("user").(*entities.User)
	desktop := desktopSessionFrom(c)
	var token *entities.ApiToken
	if value, exists := c.Get("token"); exists {
		token, _ = value.(*entities.ApiToken)
	}

	limitKey := "user:" + user.ID.String()
	if desktop != nil {
		limitKey = "session:" + desktop.ID.String()
	}
	if !auth.AllowConnectorWrite(c.Request.Context(), limitKey) {
		errors.ReturnWithError(c, carrier.ErrRateLimited)
		return nil, false
	}

	cr := &entities.Carrier{}
	if res := db.DB.Where("market_id = ?", marketID).First(cr); res.Error != nil {
		// Only callers that may write any carrier learn whether it exists.
		if desktop == nil && (user.IsAdmin || (token != nil && token.HasFullWriteAccess)) {
			errors.ReturnWithError(c, carrier.ErrCarrierNotFound)
		} else {
			errors.ReturnWithError(c, carrier.ErrForbidden)
		}
		return nil, false
	}

	if !connectorWriteAllowed(user, token, desktop != nil, cr) {
		errors.ReturnWithError(c, carrier.ErrForbidden)
		return nil, false
	}

	return cr, true
}

// connectorWriteAllowed: owners may always write their carrier. A desktop app writes only its
// user's own carriers (the journal describes nothing else); other callers keep the admin and
// API-token rights. A carrier without an owner is never writable through ownership.
func connectorWriteAllowed(user *entities.User, token *entities.ApiToken, desktop bool, cr *entities.Carrier) bool {
	ownsCarrier := cr.OwnerID != nil && *cr.OwnerID == user.ID
	if desktop {
		return ownsCarrier
	}
	return ownsCarrier || user.IsAdmin || (token != nil && token.HasWriteAccessToCarrier(cr.ID))
}
