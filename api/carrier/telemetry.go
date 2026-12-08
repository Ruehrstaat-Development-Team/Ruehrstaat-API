package carrier

import (
	"net/http"
	"time"

	"ruehrstaat-backend/api/dtoerr"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"

	"github.com/gin-gonic/gin"
)

// A carrier's fuel and bank, from the owner's CarrierStats and CarrierFinance, their bank
// transfers (CarrierBankTransfer) and anyone's tritium donations (CarrierDepositFuel). Each
// part keeps the journal time it is known from, so an older line never overwrites a newer
// value.

var (
	fuelColumns    = []string{"FuelLevel", "FuelSince"}
	financeColumns = []string{"Balance", "ReserveBalance", "AvailableBalance", "FinanceSince"}
)

type financeDto struct {
	// Can be negative: upkeep the bank can't cover puts the carrier into debt.
	Balance *int64 `json:"balance" binding:"required"`
	// A bank transfer reports only the balance.
	ReserveBalance   *int64 `json:"reserveBalance"`
	AvailableBalance *int64 `json:"availableBalance"`
}

// setFuel records the tritium in the carrier's depot at journal time at.
func setFuel(cr *entities.Carrier, at time.Time, fuel int) (string, []string) {
	if isOutdated(at, cr.FuelSince) {
		return outcomeOutdated, nil
	}
	outcome := outcomeChanged
	if cr.FuelLevel == fuel {
		outcome = outcomeUnchanged
	}
	cr.FuelLevel, cr.FuelSince = fuel, &at
	return outcome, fuelColumns
}

// setFinance records the carrier's bank at journal time at. When only the balance is known
// (a bank transfer), what was held back from it before stays held back: the reserve and the
// credits set aside for buy orders, so the available balance moves with the balance.
func setFinance(cr *entities.Carrier, at time.Time, finance financeDto) (string, []string) {
	if isOutdated(at, cr.FinanceSince) {
		return outcomeOutdated, nil
	}
	balance, reserve := *finance.Balance, cr.ReserveBalance
	if finance.ReserveBalance != nil {
		reserve = *finance.ReserveBalance
	}
	// Without a journal value yet, the available balance may never have been set.
	held := cr.ReserveBalance
	if cr.FinanceSince != nil {
		held = cr.Balance - cr.AvailableBalance
	}
	available := balance - held
	if finance.AvailableBalance != nil {
		available = *finance.AvailableBalance
	}
	outcome := outcomeChanged
	if balance == cr.Balance && reserve == cr.ReserveBalance && available == cr.AvailableBalance {
		outcome = outcomeUnchanged
	}
	cr.Balance, cr.ReserveBalance, cr.AvailableBalance, cr.FinanceSince = balance, reserve, available, &at
	return outcome, financeColumns
}

// setSpace stores one SpaceUsage figure; nil (not sent) keeps what is known. It reports
// whether the value changed.
func setSpace(field **int, value *int64) bool {
	if value == nil {
		return false
	}
	space := int(*value)
	changed := *field == nil || **field != space
	*field = &space
	return changed
}

type carrierStatsDto struct {
	MarketID  string     `json:"marketId" binding:"required"`
	Timestamp *time.Time `json:"timestamp" binding:"required"`
	// CarrierStats SpaceUsage: everything stored, and the hold's size.
	Cargo    int64 `json:"cargo" binding:"min=0,max=100000"`
	Capacity int64 `json:"capacity" binding:"min=0,max=100000"`
	// The rest of SpaceUsage (Crew is the services' space); older apps don't send it.
	Services    *int64 `json:"services" binding:"omitempty,min=0,max=100000"`
	ShipPacks   *int64 `json:"shipPacks" binding:"omitempty,min=0,max=100000"`
	ModulePacks *int64 `json:"modulePacks" binding:"omitempty,min=0,max=100000"`
	Reserved    *int64 `json:"reserved" binding:"omitempty,min=0,max=100000"`
	// FuelLevel and Finance; older apps send only the hold.
	Fuel    *int        `json:"fuel" binding:"omitempty,min=0,max=1000"`
	Finance *financeDto `json:"finance"`
}

// PUT /carrier/connector/stats: the owner opened carrier management (CarrierStats).
func carrierStats(c *gin.Context) {
	dto := carrierStatsDto{}
	if err := c.ShouldBindJSON(&dto); err != nil {
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}
	cr, ok := connectorCarrier(c, dto.MarketID)
	if !ok {
		return
	}
	at := journalTime(dto.Timestamp, time.Now(), maxClockSkew)
	response := gin.H{"success": true}
	ok = writeCarrier(c, cr.ID, func(cr *entities.Carrier) []string {
		var columns []string
		if isOutdated(at, cr.CargoSince) {
			response["stats"] = outcomeOutdated
		} else {
			changed := int64(cr.CargoUsed) != dto.Cargo || int64(cr.CargoSpace) != dto.Capacity
			// The game's figures replace the trades and transfers followed since the last ones.
			cr.CargoUsed, cr.CargoChange, cr.CargoSpace, cr.CargoSince = int(dto.Cargo), 0, int(dto.Capacity), &at
			for _, space := range []struct {
				field **int
				value *int64
			}{{&cr.ServicesSpace, dto.Services}, {&cr.ShipPacksSpace, dto.ShipPacks}, {&cr.ModulePacksSpace, dto.ModulePacks}, {&cr.CargoReserved, dto.Reserved}} {
				changed = setSpace(space.field, space.value) || changed
			}
			response["stats"] = outcomeUnchanged
			if changed {
				response["stats"] = outcomeChanged
			}
			columns = append(columns, cargoStatsColumns...)
		}
		if dto.Fuel != nil {
			outcome, changed := setFuel(cr, at, *dto.Fuel)
			response["fuel"], columns = outcome, append(columns, changed...)
		}
		if dto.Finance != nil {
			outcome, changed := setFinance(cr, at, *dto.Finance)
			response["finance"], columns = outcome, append(columns, changed...)
		}
		return columns
	})
	if ok {
		c.JSON(http.StatusOK, response)
	}
}

type carrierFuelDto struct {
	MarketID  string     `json:"marketId" binding:"required"`
	Timestamp *time.Time `json:"timestamp" binding:"required"`
	// The depot's level after the donation (CarrierDepositFuel Total).
	Fuel *int `json:"fuel" binding:"required,min=0,max=1000"`
}

// PUT /carrier/connector/fuel: a commander donated tritium (CarrierDepositFuel).
func carrierFuel(c *gin.Context) {
	dto := carrierFuelDto{}
	if err := c.ShouldBindJSON(&dto); err != nil {
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}
	cr, ok := connectorCarrier(c, dto.MarketID)
	if !ok {
		return
	}
	at := journalTime(dto.Timestamp, time.Now(), maxClockSkew)
	outcome := ""
	ok = writeCarrier(c, cr.ID, func(cr *entities.Carrier) []string {
		var columns []string
		outcome, columns = setFuel(cr, at, *dto.Fuel)
		return columns
	})
	if ok {
		c.JSON(http.StatusOK, gin.H{"success": true, "fuel": outcome})
	}
}

type carrierFinanceDto struct {
	MarketID  string     `json:"marketId" binding:"required"`
	Timestamp *time.Time `json:"timestamp" binding:"required"`
	financeDto
}

// PUT /carrier/connector/finance: the owner opened the finance tab (CarrierFinance) or moved
// credits to or from the carrier (CarrierBankTransfer, balance only).
func carrierFinance(c *gin.Context) {
	dto := carrierFinanceDto{}
	if err := c.ShouldBindJSON(&dto); err != nil {
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}
	cr, ok := connectorCarrier(c, dto.MarketID)
	if !ok {
		return
	}
	at := journalTime(dto.Timestamp, time.Now(), maxClockSkew)
	outcome := ""
	ok = writeCarrier(c, cr.ID, func(cr *entities.Carrier) []string {
		var columns []string
		outcome, columns = setFinance(cr, at, dto.financeDto)
		return columns
	})
	if ok {
		c.JSON(http.StatusOK, gin.H{"success": true, "finance": outcome})
	}
}
