package auth

import (
	"ruehrstaat-backend/api/dtoerr"
	"ruehrstaat-backend/auth"
	"ruehrstaat-backend/errors"

	"github.com/gin-gonic/gin"
)

func requestPassiveLoginToken(c *gin.Context) {
	token, sessionId, err := auth.StartPassiveLogin(c, c.Query("client") == "desktop", c.Query("device"))
	if err != nil {
		errors.ReturnWithError(c, err)
		return
	}

	c.JSON(200, gin.H{"token": token, "sessionId": sessionId})
}

type VerifyPassiveLoginTokenDTO struct {
	Token string `json:"token"`
}

func verifyPassiveLoginToken(c *gin.Context) {
	// Approving hands out a long-lived credential, so it needs a recent sign-in.
	user, session, err := auth.RequireFreshBrowserSession(c)
	if err != nil {
		errors.ReturnWithError(c, err)
		return
	}

	verifyDTO := VerifyPassiveLoginTokenDTO{}
	if err := c.ShouldBindJSON(&verifyDTO); err != nil {
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}

	if err := auth.ApprovePassiveLogin(c, verifyDTO.Token, user, session); err != nil {
		errors.ReturnWithError(c, err)
		return
	}

	c.JSON(200, gin.H{"message": "Token verified"})
}

type CompletePassiveLoginDTO struct {
	Token     string `json:"token"`
	SessionID string `json:"sessionId"`
}

func completePassiveLogin(c *gin.Context) {
	if err := auth.ValidateSessionEstablishingRequest(c.Request); err != nil {
		errors.ReturnWithError(c, err)
		return
	}

	dto := CompletePassiveLoginDTO{}
	if err := c.ShouldBindJSON(&dto); err != nil {
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}

	// A desktop session only reaches the non-browser client that asked for it (the poll is
	// bound to the kind of client that started the login).
	pair, desktop, err := auth.PollPassiveLogin(c, dto.SessionID)
	if err != nil {
		errors.ReturnWithError(c, err)
		return
	}

	if desktop {
		writeDesktopTokenResponse(c, pair)
		return
	}

	writeSessionTokenResponse(c, pair)
}
