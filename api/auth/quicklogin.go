package auth

import (
	"ruehrstaat-backend/api/dtoerr"
	"ruehrstaat-backend/auth"
	"ruehrstaat-backend/errors"

	"github.com/gin-gonic/gin"
)

func requestQuickLoginToken(c *gin.Context) {
	token, sessionId, err := auth.StartQuickLogin(c)
	if err != nil {
		errors.ReturnWithError(c, err)
		return
	}

	c.JSON(200, gin.H{"token": token, "sessionId": sessionId})
}

type verifyQuickLoginTokenDTO struct {
	Token string `json:"token"`
}

func verifyQuickLoginToken(c *gin.Context) {
	// Approving signs another device in, so it needs a recent sign-in.
	user, session, err := auth.RequireFreshBrowserSession(c)
	if err != nil {
		errors.ReturnWithError(c, err)
		return
	}

	verifyDTO := verifyQuickLoginTokenDTO{}
	if err := c.ShouldBindJSON(&verifyDTO); err != nil {
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}

	if err := auth.ApproveQuickLogin(c, verifyDTO.Token, user, session); err != nil {
		errors.ReturnWithError(c, err)
		return
	}

	c.JSON(200, gin.H{"message": "Token verified"})
}

type completeQuickLoginDTO struct {
	Token     string `json:"token"`
	SessionID string `json:"sessionId"`
}

func completeQuickLogin(c *gin.Context) {
	if err := auth.ValidateSessionEstablishingRequest(c.Request); err != nil {
		errors.ReturnWithError(c, err)
		return
	}

	dto := completeQuickLoginDTO{}
	if err := c.ShouldBindJSON(&dto); err != nil {
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}

	pair, err := auth.PollQuickLogin(c, dto.SessionID)
	if err != nil {
		errors.ReturnWithError(c, err)
		return
	}

	writeSessionTokenResponse(c, pair)
}
