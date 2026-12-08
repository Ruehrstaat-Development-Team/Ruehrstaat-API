package auth

import (
	"net/http"
	"ruehrstaat-backend/api/dtoerr"
	"ruehrstaat-backend/auth"
	"ruehrstaat-backend/errors"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// desktopTokenResponse is what a desktop app receives when it links or refreshes. The refresh
// token travels in the body because there is no browser to keep a cookie.
type desktopTokenResponse struct {
	Token        string `json:"token"`
	ExpiresAt    int64  `json:"expiresAt"`
	RefreshToken string `json:"refreshToken"`
}

func writeDesktopTokenResponse(c *gin.Context, pair *auth.TokenPair) {
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, desktopTokenResponse{Token: pair.IdenityToken, ExpiresAt: pair.ExpiresAt, RefreshToken: pair.RefreshToken})
}

type desktopRefreshDTO struct {
	RefreshToken string `json:"refreshToken" binding:"required"`
}

func requireNonBrowser(c *gin.Context) bool {
	if auth.IsNonBrowserRequest(c.Request) {
		return true
	}
	errors.ReturnWithError(c, auth.ErrDesktopRequestFromBrowser)
	return false
}

func refreshDesktopSession(c *gin.Context) {
	if !requireNonBrowser(c) {
		return
	}

	dto := desktopRefreshDTO{}
	if err := c.ShouldBindJSON(&dto); err != nil {
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}

	pair, err := auth.RefreshDesktopSession(c, dto.RefreshToken)
	if err == auth.ErrUsedRefreshToken {
		c.Error(err.Error())
		errors.ReturnWithError(c, auth.ErrInvalidToken)
		return
	}
	if err == auth.ErrUserBanned {
		c.Error(err.Error())
		errors.ReturnWithError(c, err)
		return
	}
	if err != nil {
		c.Error(err.Error())
		errors.ReturnWithError(c, auth.ErrServer)
		return
	}

	writeDesktopTokenResponse(c, pair)
}

func logoutDesktopSession(c *gin.Context) {
	if !requireNonBrowser(c) {
		return
	}

	dto := desktopRefreshDTO{}
	if err := c.ShouldBindJSON(&dto); err != nil {
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}

	if err := auth.LogoutDesktopSession(c, dto.RefreshToken); err != nil {
		if err == auth.ErrInvalidToken {
			errors.ReturnWithError(c, err)
			return
		}
		c.Error(err.Error())
		errors.ReturnWithError(c, auth.ErrServer)
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "Desktop app signed out"})
}

func getDesktopUser(c *gin.Context) {
	user, session, err := auth.RequireDesktopAuth(c)
	if err != nil {
		errors.ReturnWithError(c, err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"id":           user.ID,
		"nickname":     user.Nickname,
		"cmdrName":     user.CmdrName,
		"altCmdrNames": user.AltCmdrNameList(),
		"deviceName":   session.DeviceName,
	})
}

type desktopDeviceResponse struct {
	ID         uuid.UUID  `json:"id"`
	DeviceName *string    `json:"deviceName"`
	CreatedAt  time.Time  `json:"createdAt"`
	LastUsedAt *time.Time `json:"lastUsedAt"`
	ExpiresAt  time.Time  `json:"expiresAt"`
}

func listDesktopDevices(c *gin.Context) {
	user, err := auth.RequireSessionBoundAuth(c)
	if err != nil {
		errors.ReturnWithError(c, err)
		return
	}

	sessions, dbErr := auth.ListDesktopSessions(c.Request.Context(), user.ID)
	if dbErr != nil {
		c.Error(dbErr)
		errors.ReturnWithError(c, auth.ErrServer)
		return
	}

	devices := make([]desktopDeviceResponse, 0, len(sessions))
	for _, s := range sessions {
		devices = append(devices, desktopDeviceResponse{ID: s.ID, DeviceName: s.DeviceName, CreatedAt: s.CreatedAt, LastUsedAt: s.LastUsedAt, ExpiresAt: s.ExpiresAt})
	}
	c.JSON(http.StatusOK, devices)
}

func revokeDesktopDevice(c *gin.Context) {
	user, err := auth.RequireSessionBoundAuth(c)
	if err != nil {
		errors.ReturnWithError(c, err)
		return
	}

	sessionID, parseErr := uuid.Parse(c.Param("id"))
	if parseErr != nil {
		errors.ReturnWithError(c, auth.ErrInvalidUUID)
		return
	}

	if err := auth.RevokeDesktopSessionForUser(c.Request.Context(), user.ID, sessionID); err != nil {
		if err == auth.ErrInvalidSession {
			errors.ReturnWithError(c, err)
			return
		}
		c.Error(err.Error())
		errors.ReturnWithError(c, auth.ErrServer)
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "Desktop app signed out"})
}
