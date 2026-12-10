package auth

import "ruehrstaat-backend/errors"

var (
	ErrPackageAuth = errors.NewPackage("Authentication", "A")
)

// codes
// 1xxx - invalid something
// 2xxx - not found
// 3xxx - already done / exists
// 4xxx - forbidden
// 5xxx - server error

// 8xxx - Admin errors
// 9xxx - other
// 9999 - unknown error

var (
	ErrInvalidToken            = errors.New(1001, *ErrPackageAuth, 401, "", "Invalid token")
	ErrInvalidEmail            = errors.New(1002, *ErrPackageAuth, 400, "", "Invalid email")
	ErrInvalidActivationToken  = errors.New(1003, *ErrPackageAuth, 400, "", "Invalid activation token")
	ErrInvalidResetToken       = errors.New(1004, *ErrPackageAuth, 400, "", "Invalid reset token")
	ErrInvalidUUID             = errors.New(1005, *ErrPackageAuth, 400, "", "Invalid uuid")
	ErrInvalidEmailChangeToken = errors.New(1006, *ErrPackageAuth, 400, "", "Invalid email change token")
	ErrInvalidState            = errors.New(1007, *ErrPackageAuth, 400, "", "Invalid state")
	ErrInvalidSession          = errors.New(1008, *ErrPackageAuth, 400, "", "Invalid session")
	ErrInvalidUserHandle       = errors.New(1009, *ErrPackageAuth, 400, "", "Invalid user handle")
	ErrNoActivationToken       = errors.New(1010, *ErrPackageAuth, 400, "", "No activation token")
	ErrNoActivationState       = errors.New(1011, *ErrPackageAuth, 400, "", "No activation state")
	ErrInvalidActivationState  = errors.New(1012, *ErrPackageAuth, 400, "", "Invalid activation state")
	ErrEmailDidNotChange       = errors.New(1013, *ErrPackageAuth, 400, "", "Email did not change")
	ErrInvalidLocale           = errors.New(1014, *ErrPackageAuth, 400, "", "Invalid locale")
	ErrInvalidOTPCode          = errors.New(1015, *ErrPackageAuth, 400, "", "Invalid OTP code")
	ErrInvalidAudience         = errors.New(1016, *ErrPackageAuth, 401, "", "Invalid token audience")
	ErrPasswordTooWeak         = errors.New(1017, *ErrPackageAuth, 400, "", "Password does not meet security requirements")
	ErrInvalidRedirectUrl      = errors.New(1018, *ErrPackageAuth, 400, "", "Invalid redirect url")
	ErrInvalidFido2Ceremony    = errors.New(1019, *ErrPackageAuth, 400, "", "Invalid FIDO2 ceremony")
	ErrInvalidSquadronRank     = errors.New(1020, *ErrPackageAuth, 400, "", "Invalid squadron rank")
	ErrInvalidAltCmdrNames     = errors.New(1021, *ErrPackageAuth, 400, "", "Invalid other commander names")
	ErrCmdrNameRequired        = errors.New(1022, *ErrPackageAuth, 400, "", "CMDR name is required")

	ErrInvalidSigningMethod = errors.New(1901, *ErrPackageAuth, 500, "", "Invalid signing method")

	ErrUserNotFound                 = errors.New(2001, *ErrPackageAuth, 404, "", "User not found")
	ErrUserNotActivated             = errors.New(2002, *ErrPackageAuth, 428, "", "User not activated")
	ErrUserOtpMissing               = errors.New(2003, *ErrPackageAuth, 428, "", "User otp missing")
	ErrResetNotRequested            = errors.New(2004, *ErrPackageAuth, 400, "", "Reset not requested")
	ErrEmailChangeNotRequested      = errors.New(2005, *ErrPackageAuth, 400, "", "Email change not requested")
	ErrRedirectUrlMissing           = errors.New(2006, *ErrPackageAuth, 400, "", "Redirect url missing")
	ErrStateIsMissing               = errors.New(2007, *ErrPackageAuth, 400, "", "State is missing")
	ErrCodeIsMissing                = errors.New(2008, *ErrPackageAuth, 400, "", "Code is missing")
	ErrDiscordNotLinked             = errors.New(2009, *ErrPackageAuth, 400, "", "Discord not linked")
	ErrFidoNameIsMissing            = errors.New(2010, *ErrPackageAuth, 400, "", "Fido name is missing")
	ErrOTPIsNotSet                  = errors.New(2011, *ErrPackageAuth, 400, "", "OTP is not set")
	ErrOTPIsNotVerified             = errors.New(2012, *ErrPackageAuth, 400, "", "OTP is not verified")
	ErrUserOtpRateLimited           = errors.New(2013, *ErrPackageAuth, 429, "", "Too many invalid OTP attempts")
	ErrRecentAuthenticationRequired = errors.New(2014, *ErrPackageAuth, 428, "", "Recent authentication required")

	ErrEmailTaken               = errors.New(3001, *ErrPackageAuth, 400, "", "Email taken")
	ErrUserAlreadyActivated     = errors.New(3002, *ErrPackageAuth, 409, "", "User already activated")
	ErrDiscordAlreadyLinked     = errors.New(3003, *ErrPackageAuth, 409, "", "Discord already linked")
	ErrOTPAlreadySet            = errors.New(3004, *ErrPackageAuth, 409, "", "OTP already set")
	ErrOTPAlreadyVerified       = errors.New(3005, *ErrPackageAuth, 409, "", "OTP already verified")
	ErrDuplicateFidoDisplayName = errors.New(3006, *ErrPackageAuth, 409, "", "FIDO display name already exists")
	// The authenticator's signature counter went backwards; the passkey is disabled.
	ErrPasskeyCloned = errors.New(3007, *ErrPackageAuth, 403, "", "Passkey appears to be cloned")

	ErrForbidden                        = errors.New(4000, *ErrPackageAuth, 403, "", "Forbidden")
	ErrUnauthorized                     = errors.New(4001, *ErrPackageAuth, 401, "", "Unauthorized")
	ErrUserBanned                       = errors.New(4002, *ErrPackageAuth, 403, "", "User banned")
	ErrUserOtpWrong                     = errors.New(4003, *ErrPackageAuth, 403, "", "User otp wrong")
	ErrInvalidCredentials               = errors.NewWithInternalMessage(4004, *ErrPackageAuth, 403, "", "Invalid credentials", "In sentry additional error above might be attached")
	ErrUserNotFoundOrInvalidCredentials = errors.NewWithInternalMessage(4005, *ErrPackageAuth, 404, "", "User not found or invalid credentials", "In sentry see above error for more details.")
	// The desktop app read a journal of a commander that is none of the account's.
	ErrOtherCommander = errors.New(4007, *ErrPackageAuth, 403, "", "Commander is not on this account")

	ErrServer                          = errors.New(5001, *ErrPackageAuth, 500, "", "Internal server error")
	ErrQuickloginTokenRequestFailed    = errors.NewWithInternalMessage(5002, *ErrPackageAuth, 400, "", "Could not request quicklogin token", "In sentry see above error for more details.")
	ErrQuickloginTokenValidationFailed = errors.NewWithInternalMessage(5003, *ErrPackageAuth, 400, "", "Could not validate quicklogin token", "In sentry see above error for more details.")
	ErrQuickloginCompletionFailed      = errors.NewWithInternalMessage(5004, *ErrPackageAuth, 400, "", "Could not complete quicklogin", "In sentry see above error for more details.")

	ErrPassiveLoginTokenRequestFailed    = errors.NewWithInternalMessage(5012, *ErrPackageAuth, 400, "", "Could not request passive login token", "In sentry see above error for more details.")
	ErrPassiveLoginTokenValidationFailed = errors.NewWithInternalMessage(5013, *ErrPackageAuth, 400, "", "Could not validate passive login token", "In sentry see above error for more details.")
	ErrPassiveLoginCompletionFailed      = errors.NewWithInternalMessage(5014, *ErrPackageAuth, 400, "", "Could not complete passive login", "In sentry see above error for more details.")
	ErrPassiveLoginTokenNotYetVerified   = errors.NewWithInternalMessage(5015, *ErrPackageAuth, 400, "", "Passive login token not yet verified", "In sentry see above error for more details.")

	ErrAdminFailedToGetFromDB    = errors.NewWithInternalMessage(8001, *ErrPackageAuth, 500, "", "Failed to get user from db", "In sentry see above error for more details.")
	ErrAdminFailedToRegisterUser = errors.NewWithInternalMessage(8002, *ErrPackageAuth, 500, "", "Failed to register user", "In sentry see above error for more details.")
	ErrAdminFailedToSaveToDB     = errors.NewWithInternalMessage(8003, *ErrPackageAuth, 500, "", "Failed to save user to db", "In sentry see above error for more details.")
	ErrAdminFailedToUpdateDB     = errors.NewWithInternalMessage(8004, *ErrPackageAuth, 500, "", "Failed to update user in db", "In sentry see above error for more details.")

	ErrAbsoluteExpReached             = errors.New(9001, *ErrPackageAuth, 401, "", "Absolute expiration reached")
	ErrUsedRefreshToken               = errors.New(9002, *ErrPackageAuth, 400, "", "Used refresh token")
	ErrRegistrationDisabled           = errors.New(9003, *ErrPackageAuth, 403, "", "Registration is disabled")
	ErrLoginRateLimited               = errors.New(9004, *ErrPackageAuth, 429, "", "Too many failed login attempts")
	ErrPasswordResetRateLimited       = errors.New(9005, *ErrPackageAuth, 429, "", "Too many password reset requests")
	ErrRegistrationRateLimited        = errors.New(9006, *ErrPackageAuth, 429, "", "Too many registration attempts")
	ErrEmailAmbiguous                 = errors.NewWithInternalMessage(9007, *ErrPackageAuth, 500, "", "Email is ambiguous", "Multiple users share the same normalized email")
	ErrQuickloginRateLimited          = errors.New(9008, *ErrPackageAuth, 429, "", "Too many failed quicklogin verification attempts")
	ErrQuickloginRequestRateLimited   = errors.New(9009, *ErrPackageAuth, 429, "", "Too many quicklogin token requests")
	ErrPassiveLoginRequestRateLimited = errors.New(9010, *ErrPackageAuth, 429, "", "Too many passive login token requests")
	ErrPassiveLoginRateLimited        = errors.New(9011, *ErrPackageAuth, 429, "", "Too many failed passive login verification attempts")
)
