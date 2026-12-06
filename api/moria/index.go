package moria

import (
	"ruehrstaat-backend/errors"
	"ruehrstaat-backend/logging"
	"ruehrstaat-backend/serialize"
	"ruehrstaat-backend/services/moria"

	"github.com/gin-gonic/gin"
)

var log = logging.Logger{Package: "api/moria"}

func RegisterRoutes(api *gin.RouterGroup) {
	moriaApi := api.Group("/moria")

	moriaApi.GET("/info", getMoriaInfo)
}

// Public: it only names the media host and its file scheme, and every visitor's browser loads
// the carrier images from that host anyway, so visitors need it to see them too.
func getMoriaInfo(c *gin.Context) {
	moriaInfo := moria.GetMoriaInfo()
	if moriaInfo == nil {
		errors.ReturnWithError(c, moria.ErrMoriaDisabled)
		return
	}

	serialize.JSON[moria.MoriaInfo](c, (&serialize.MoriaInfoSerializer{}).ParseFlags(c), *moriaInfo)
}
