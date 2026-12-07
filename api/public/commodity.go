package public

import (
	"net/http"

	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/services/commodity"

	"github.com/gin-gonic/gin"
)

type commodityResponse struct {
	ID       int64                  `json:"id"`
	Symbol   string                 `json:"symbol"`
	Name     string                 `json:"name"`
	Category string                 `json:"category"`
	Kind     entities.CommodityKind `json:"kind"`
}

// publicGetCommodities lists the game's commodities, by category and name.
func publicGetCommodities(c *gin.Context) {
	all := commodity.All()
	out := make([]commodityResponse, 0, len(all))
	for _, item := range all {
		out = append(out, commodityResponse{ID: item.ID, Symbol: item.Symbol, Name: item.Name, Category: item.Category, Kind: item.Kind})
	}
	c.Header("Cache-Control", "public, max-age=600")
	c.JSON(http.StatusOK, out)
}
