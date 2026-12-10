package auth

type registerBody struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	CmdrName string `json:"cmdrName"`
}

type loginBody struct {
	Email    string  `json:"email" binding:"required"`
	Password string  `json:"password" binding:"required"`
	Otp      *string `json:"otp"`
}

type loginTotpBody struct {
	State string `json:"state"` // empty for a Discord login, whose state is in its cookie
	Code  string `json:"code" binding:"required"`
}
