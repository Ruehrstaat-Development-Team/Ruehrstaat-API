package users

import (
	"net/http"
	"ruehrstaat-backend/auth"
	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"
	"ruehrstaat-backend/logging"
	"ruehrstaat-backend/services/user_service"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func isBrowserNavigationRequest(c *gin.Context) bool {
	if c.Request.Method != http.MethodGet {
		return false
	}
	if strings.EqualFold(c.GetHeader("Sec-Fetch-Mode"), "navigate") {
		return true
	}
	accept := strings.ToLower(c.GetHeader("Accept"))
	return strings.Contains(accept, "text/html")
}

// redirectDiscordLink sends the browser back to the settings page the link began on.
func redirectDiscordLink(c *gin.Context, redirectTo string, success bool) {
	c.Redirect(http.StatusTemporaryRedirect, auth.AppendRedirectQuery(redirectTo, map[string]string{"success": strconv.FormatBool(success), "rs": "1"}))
}

// handleDiscordLinkCallbackFailure answers a callback that is not one of this browser's links,
// so there is no redirect target of its own.
func handleDiscordLinkCallbackFailure(c *gin.Context, rstErr *errors.RstError) {
	if isBrowserNavigationRequest(c) {
		if target, err := auth.NormalizeFrontendRedirectTarget("", true); err == nil {
			redirectDiscordLink(c, target, false)
			return
		}
	}
	errors.ReturnWithError(c, rstErr)
}

func beginDiscordLink(c *gin.Context) {
	user, session, authErr := auth.RequireFreshBrowserSession(c)
	if authErr != nil {
		c.Error(authErr.Error())
		errors.ReturnWithError(c, authErr)
		return
	}

	if user.DiscordId != nil {
		logging.LogSecurityEvent(logging.SecurityEvent{EventType: logging.EventDiscordLinkFailed, UserID: &user.ID, Email: user.Email, IPAddress: c.ClientIP(), Success: false, ErrorReason: "already_linked"})
		errors.ReturnWithError(c, auth.ErrDiscordAlreadyLinked)
		return
	}

	redirectTo, redirectErr := auth.NormalizeFrontendRedirectTarget(c.Query("redirect_to"), true)
	if redirectErr != nil {
		errors.ReturnWithError(c, redirectErr)
		return
	}

	url, err := auth.BeginDiscordLink(c, user, session, redirectTo)
	if err != nil {
		errors.ReturnWithError(c, err)
		return
	}

	c.JSON(200, gin.H{"url": url})
}

// discordLinkCallback sends the browser back to the link's redirect target with
// success=true|false and rs=1.
func discordLinkCallback(c *gin.Context) {
	if c.Query("state") == "" {
		handleDiscordLinkCallbackFailure(c, auth.ErrStateIsMissing)
		return
	}

	link, authErr := auth.CompleteDiscordLink(c)
	if link == nil {
		handleDiscordLinkCallbackFailure(c, authErr)
		return
	}
	if authErr != nil {
		logging.LogSecurityEvent(logging.SecurityEvent{EventType: logging.EventDiscordLinkFailed, UserID: &link.UserID, IPAddress: c.ClientIP(), Success: false, ErrorReason: "session_mismatch"})
		redirectDiscordLink(c, link.RedirectTo, false)
		return
	}

	user := link.User
	details := map[string]any{"discord_id": link.DiscordID, "discord_name": link.DiscordName}
	err := user_service.WithLockedUser(c.Request.Context(), db.DB, user.ID, func(tx *gorm.DB, lockedUser *entities.User) error {
		if lockedUser.DiscordId != nil {
			return auth.ErrDiscordAlreadyLinked.Error()
		}
		// discord_id is unique, also among deleted accounts.
		var holders int64
		if err := tx.Unscoped().Model(&entities.User{}).Where("discord_id = ?", link.DiscordID).Count(&holders).Error; err != nil {
			return err
		}
		if holders > 0 {
			return auth.ErrDiscordAlreadyLinked.Error()
		}
		lockedUser.DiscordId = &link.DiscordID
		lockedUser.DiscordName = &link.DiscordName
		return user_service.SaveUserColumns(c.Request.Context(), tx, lockedUser, "DiscordId", "DiscordName")
	})
	if err != nil {
		reason := "db_update_failed"
		if err.Error() == auth.ErrDiscordAlreadyLinked.String() {
			reason = "already_linked"
		} else {
			c.Error(err)
		}
		logging.LogSecurityEvent(logging.SecurityEvent{EventType: logging.EventDiscordLinkFailed, UserID: &user.ID, Email: user.Email, IPAddress: c.ClientIP(), Success: false, ErrorReason: reason, Details: details})
		redirectDiscordLink(c, link.RedirectTo, false)
		return
	}
	logging.LogSecurityEvent(logging.SecurityEvent{EventType: logging.EventDiscordLinked, UserID: &user.ID, Email: user.Email, IPAddress: c.ClientIP(), Success: true, Details: details})

	redirectDiscordLink(c, link.RedirectTo, true)
}

func unlinkDiscord(c *gin.Context) {
	user, _, authErr := auth.RequireFreshBrowserSession(c)
	if authErr != nil {
		c.Error(authErr.Error())
		errors.ReturnWithError(c, authErr)
		return
	}

	if err := user_service.WithLockedUser(c.Request.Context(), db.DB, user.ID, func(tx *gorm.DB, lockedUser *entities.User) error {
		if lockedUser.DiscordId == nil {
			return auth.ErrDiscordNotLinked.Error()
		}
		lockedUser.DiscordId = nil
		lockedUser.DiscordName = nil
		return user_service.SaveUserColumns(c.Request.Context(), tx, lockedUser, "DiscordId", "DiscordName")
	}); err != nil {
		if err.Error() == auth.ErrDiscordNotLinked.String() {
			logging.LogSecurityEvent(logging.SecurityEvent{EventType: logging.EventDiscordUnlinkFailed, UserID: &user.ID, Email: user.Email, IPAddress: c.ClientIP(), Success: false, ErrorReason: "not_linked"})
			errors.ReturnWithError(c, auth.ErrDiscordNotLinked)
			return
		}
		logging.LogSecurityEvent(logging.SecurityEvent{EventType: logging.EventDiscordUnlinkFailed, UserID: &user.ID, Email: user.Email, IPAddress: c.ClientIP(), Success: false, ErrorReason: "db_update_failed"})
		c.Error(err)
		panic(err)
	}
	logging.LogSecurityEvent(logging.SecurityEvent{EventType: logging.EventDiscordUnlinked, UserID: &user.ID, Email: user.Email, IPAddress: c.ClientIP(), Success: true})

	c.JSON(200, gin.H{"success": true})
}
