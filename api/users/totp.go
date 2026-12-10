package users

import (
	"ruehrstaat-backend/api/dtoerr"
	"ruehrstaat-backend/auth"
	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"
	"ruehrstaat-backend/logging"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func logTotpFailure(c *gin.Context, user *entities.User, action string, reason string) {
	logging.LogSecurityEvent(logging.SecurityEvent{EventType: logging.Event2FAFailed, UserID: &user.ID, Email: user.Email, IPAddress: c.ClientIP(), Success: false, ErrorReason: reason, Details: map[string]any{"action": action}})
}

func beginTotp(c *gin.Context) {
	user, _, authErr := auth.RequireFreshBrowserSession(c)
	if authErr != nil {
		c.Error(authErr.Error())
		errors.ReturnWithError(c, authErr)
		return
	}

	if user.OtpActive {
		logTotpFailure(c, user, "begin_totp", "already_enabled")
		errors.ReturnWithError(c, auth.ErrOTPAlreadySet)
		return
	}

	url, err := auth.BeginTOTPEnrollment(c.Request.Context(), user)
	if err == auth.ErrOTPAlreadySet {
		logTotpFailure(c, user, "begin_totp", "already_enabled")
		errors.ReturnWithError(c, err)
		return
	}
	if err != nil {
		c.Error(err.Error())
		panic(err)
	}

	c.JSON(200, gin.H{"url": url})
}

func verifyTotp(c *gin.Context) {
	user, _, authErr := auth.RequireFreshBrowserSession(c)
	if authErr != nil {
		c.Error(authErr.Error())
		errors.ReturnWithError(c, authErr)
		return
	}

	dto := &struct {
		Code string `json:"code" binding:"required"`
	}{}
	if err := c.ShouldBindJSON(dto); err != nil {
		c.Error(err)
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}

	codes, err := auth.VerifyTOTPEnrollment(c, user, dto.Code)
	switch err {
	case nil:
	case auth.ErrOTPIsNotSet:
		logTotpFailure(c, user, "verify_totp", "not_enabled")
		errors.ReturnWithError(c, err)
		return
	case auth.ErrOTPAlreadyVerified:
		logTotpFailure(c, user, "verify_totp", "already_verified")
		errors.ReturnWithError(c, err)
		return
	case auth.ErrInvalidOTPCode:
		logTotpFailure(c, user, "verify_totp", "invalid_otp")
		errors.ReturnWithError(c, err)
		return
	case auth.ErrUserOtpRateLimited:
		logTotpFailure(c, user, "verify_totp", "otp_rate_limited")
		errors.ReturnWithError(c, err)
		return
	default:
		c.Error(err.Error())
		panic(err)
	}

	logging.Log2FAEnabled(user.ID, user.Email, c.ClientIP())

	c.JSON(200, gin.H{
		"message": "TOTP verified successfully",
		"codes":   codes,
	})
}

func disableTotp(c *gin.Context) {
	user, _, authErr := auth.RequireFreshBrowserSession(c)
	if authErr != nil {
		c.Error(authErr.Error())
		errors.ReturnWithError(c, authErr)
		return
	}

	dto := &struct {
		Code string `json:"code" binding:"required"`
	}{}
	if err := c.ShouldBindJSON(dto); err != nil {
		c.Error(err)
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}

	if !user.OtpActive {
		logTotpFailure(c, user, "disable_totp", "not_enabled")
		errors.ReturnWithError(c, auth.ErrOTPIsNotSet)
		return
	}
	if !user.OtpVerified {
		logTotpFailure(c, user, "disable_totp", "not_verified")
		errors.ReturnWithError(c, auth.ErrOTPIsNotVerified)
		return
	}

	switch err := auth.DisableTOTP(c, user, dto.Code); err {
	case nil:
	case auth.ErrOTPIsNotSet:
		logTotpFailure(c, user, "disable_totp", "not_enabled")
		errors.ReturnWithError(c, err)
		return
	case auth.ErrInvalidOTPCode:
		logTotpFailure(c, user, "disable_totp", "invalid_otp")
		errors.ReturnWithError(c, err)
		return
	case auth.ErrUserOtpRateLimited:
		logTotpFailure(c, user, "disable_totp", "otp_rate_limited")
		errors.ReturnWithError(c, err)
		return
	default:
		c.Error(err.Error())
		panic(err)
	}
	logging.Log2FADisabled(user.ID, user.Email, c.ClientIP())

	c.JSON(200, gin.H{"message": "TOTP disabled successfully"})
}

func requestUrlForVerification(c *gin.Context) {
	user, _, authErr := auth.RequireFreshBrowserSession(c)
	if authErr != nil {
		c.Error(authErr.Error())
		errors.ReturnWithError(c, authErr)
		return
	}

	if !user.OtpActive {
		logTotpFailure(c, user, "request_totp_url", "not_enabled")
		errors.ReturnWithError(c, auth.ErrOTPIsNotSet)
		return
	}
	if user.OtpVerified {
		logTotpFailure(c, user, "request_totp_url", "already_verified")
		errors.ReturnWithError(c, auth.ErrOTPAlreadyVerified)
		return
	}

	// A new secret: the pending one is not shown again.
	url, err := auth.BeginTOTPEnrollment(c.Request.Context(), user)
	if err == auth.ErrOTPAlreadySet {
		logTotpFailure(c, user, "request_totp_url", "already_verified")
		errors.ReturnWithError(c, auth.ErrOTPAlreadyVerified)
		return
	}
	if err != nil {
		c.Error(err.Error())
		panic(err)
	}

	c.JSON(200, gin.H{"url": url})
}

func removeTotp(c *gin.Context) {
	admin, _, authErr := auth.RequireFreshAdminSession(c)
	if authErr != nil {
		errors.ReturnWithError(c, authErr)
		return
	}

	userID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		errors.ReturnWithError(c, auth.ErrInvalidUUID)
		return
	}

	user := &entities.User{}
	if err := db.DB.WithContext(c.Request.Context()).Where("id = ?", userID).First(user).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			errors.ReturnWithError(c, auth.ErrUserNotFound)
			return
		}
		c.Error(err)
		panic(err)
	}

	if rstErr := auth.RemoveTOTP(c, admin, userID); rstErr != nil {
		if rstErr == auth.ErrOTPIsNotSet {
			logTotpFailure(c, user, "admin_remove_totp", "not_enabled")
			errors.ReturnWithError(c, rstErr)
			return
		}
		c.Error(rstErr.Error())
		panic(rstErr)
	}
	logging.Log2FADisabled(userID, user.Email, c.ClientIP())

	c.JSON(200, gin.H{"message": "TOTP removed successfully"})
}
