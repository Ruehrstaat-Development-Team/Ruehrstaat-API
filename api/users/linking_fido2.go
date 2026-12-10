package users

import (
	"unicode/utf8"

	"ruehrstaat-backend/api/dtoerr"
	"ruehrstaat-backend/auth"
	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"

	"github.com/gin-gonic/gin"
	"github.com/go-webauthn/webauthn/protocol"
)

// maxPasskeyNameLength matches the website's input (maxlength="64").
const maxPasskeyNameLength = 64

func beginFido2Link(c *gin.Context) {
	user, _, err := auth.RequireFreshBrowserSession(c)
	if err != nil {
		c.Error(err.Error())
		errors.ReturnWithError(c, err)
		return
	}

	displayName := c.Query("display_name")
	if utf8.RuneCountInString(displayName) > maxPasskeyNameLength {
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}
	if displayName == "" {
		displayName = user.Email + " FIDO2 Schlüssel"
	}

	state, options, err := auth.BeginPasskeyRegistration(c, user, displayName)
	if err != nil {
		errors.ReturnWithError(c, err)
		return
	}

	c.JSON(200, gin.H{"state": state, "options": options})
}

func endFido2Link(c *gin.Context) {
	user, _, err := auth.RequireFreshBrowserSession(c)
	if err != nil {
		c.Error(err.Error())
		errors.ReturnWithError(c, err)
		return
	}

	state := c.Query("state")
	if state == "" {
		errors.ReturnWithError(c, auth.ErrStateIsMissing)
		return
	}

	pcc, perr := protocol.ParseCredentialCreationResponseBody(c.Request.Body)
	if perr != nil {
		c.Error(perr)
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}

	if err := auth.FinishPasskeyRegistration(c, user, state, pcc); err != nil {
		errors.ReturnWithError(c, err)
		return
	}

	c.JSON(200, gin.H{"success": true})
}

func unlinkFido2(c *gin.Context) {
	user, _, err := auth.RequireFreshBrowserSession(c)
	if err != nil {
		c.Error(err.Error())
		errors.ReturnWithError(c, err)
		return
	}

	name := c.Param("name")
	if name == "" {
		errors.ReturnWithError(c, auth.ErrFidoNameIsMissing)
		return
	}

	err = auth.DeleteFido2Login(c, user, user.ID, name)
	if err != nil {
		c.Error(err.Error())
		panic(err)
	}

	c.JSON(200, gin.H{"success": true})
}

func getFido2Links(c *gin.Context) {
	user, authErr := auth.RequireSessionBoundAuth(c)
	if authErr != nil {
		errors.ReturnWithError(c, authErr)
		return
	}

	logins := []entities.Fido2Login{}
	if res := db.DB.Where("user_id = ?", user.ID).Find(&logins); res.Error != nil {
		c.Error(res.Error)
		panic(res.Error)
	}

	type passkey struct {
		DisplayName string `json:"displayName"`
		// Set when a sign-in looked like a cloned authenticator; the passkey no longer signs in.
		Disabled bool `json:"disabled"`
	}
	formatted := []passkey{}
	for _, login := range logins {
		formatted = append(formatted, passkey{DisplayName: login.DisplayName, Disabled: login.Disabled})
	}

	c.JSON(200, formatted)
}
