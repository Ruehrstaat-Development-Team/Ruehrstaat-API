package users

import "ruehrstaat-backend/db/entities"

type editUserBody struct {
	Email    string `json:"email"`
	Nickname string `json:"nickname"`
	CmdrName string `json:"cmdrName"`
	// The other Elite accounts; replaces the list when given.
	AltCmdrNames *[]string `json:"altCmdrNames"`

	IsBanned *bool `json:"isBanned"`
	IsAdmin  *bool `json:"isAdmin"`
	IsEditor *bool `json:"isEditor"`

	SquadronRank *entities.SquadronRank `json:"squadronRank"`
}

type changeEmailBody struct {
	NewEmail string  `json:"newEmail" binding:"required"`
	Password string  `json:"password" binding:"required"`
	Otp      *string `json:"otp"`
}

type activateUserBody struct {
	Activation string `json:"activation" binding:"required"`
}

type requestPasswordResetBody struct {
	Email string `json:"email" binding:"required"`
}

type resetPasswordBody struct {
	ResetToken string  `json:"resetToken" binding:"required"`
	Password   string  `json:"password" binding:"required"`
	Otp        *string `json:"otp"`
}

type confirmEmailChangeBody struct {
	EmailChangeToken string `json:"emailChangeToken" binding:"required"`
}

type adminCreateUserBody struct {
	Email    string `json:"email" binding:"required"`
	Nickname string `json:"nickname" binding:"required"`
	CmdrName string `json:"cmdrName" binding:"required"`
	Password string `json:"password" binding:"required"`

	IsAdmin *bool `json:"isAdmin"`
}
