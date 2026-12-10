package auth

import (
	"context"
	stdErrors "errors"
	"fmt"
	"time"

	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"
	"ruehrstaat-backend/logging"
	"ruehrstaat-backend/util"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	noxauth "github.com/sevenitynet/octanox/auth"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

var authLog = logging.Logger{Package: "auth"}

type TokenPair struct {
	RefreshToken string    `json:"-"`
	IdenityToken string    `json:"token"`
	ExpiresAt    int64     `json:"expiresAt"` // expiry unix timestamp
	SessionID    uuid.UUID `json:"-"`
}

// apiTokenLength is the length of every API token; its first apiTokenPrefixLength characters are
// stored in clear to find tokens that have no token_sha512 yet.
const (
	apiTokenLength       = 64
	apiTokenPrefixLength = 8
)

// apiTokens authenticates the X-RST-User-Id and X-RST-Token headers.
var apiTokens = newAPITokenAuthenticator()

func newAPITokenAuthenticator() *noxauth.APITokenAuthenticator {
	authenticator, err := noxauth.NewAPITokenAuthenticator(noxauth.APITokenConfig{
		Store:       apiTokenStore{},
		UserHeader:  "X-RST-User-Id",
		TokenHeader: "X-RST-Token",
		// The store gets the raw token: one without token_sha512 needs it for the bcrypt check.
		// It hashes the token itself.
		HashToken: func(raw string) (string, error) { return raw, nil },
	})
	if err != nil {
		panic(err)
	}
	return authenticator
}

// apiTokenPrincipal is what apiTokenStore attaches to the Principal of an API token.
type apiTokenPrincipal struct {
	token *entities.ApiToken
	user  *entities.User
}

// AuthenticateApiToken authenticates a request by its API token headers. It writes no response:
// a failure is ErrUnauthorized, or ErrServer when the lookup failed.
func AuthenticateApiToken(c *gin.Context) (*entities.ApiToken, *entities.User, *errors.RstError) {
	if _, err := apiTokens.Authenticate(c); err != nil {
		if stdErrors.Is(err, noxauth.ErrUnauthorized) {
			return nil, nil, ErrUnauthorized
		}
		_ = c.Error(err)
		return nil, nil, ErrServer
	}
	p, ok := noxauth.PrincipalFromContext(c)
	if !ok {
		return nil, nil, ErrUnauthorized
	}
	authenticated, ok := p.Extra.(*apiTokenPrincipal)
	if !ok {
		return nil, nil, ErrUnauthorized
	}
	addUserToSentry(authenticated.user, c)
	return authenticated.token, authenticated.user, nil
}

type apiTokenStore struct{}

var _ noxauth.APITokenStore = apiTokenStore{}

// Lookup finds the live API token of the user by its SHA-512. A token without one yet is found
// by its prefix, checked against its bcrypt hash once and given its SHA-512.
func (apiTokenStore) Lookup(ctx context.Context, userHint string, rawToken string) (*noxauth.Principal, error) {
	userID, err := uuid.Parse(userHint)
	if err != nil || len(rawToken) != apiTokenLength {
		return nil, nil
	}
	tokenHash := util.HashToken(rawToken)

	token := &entities.ApiToken{}
	err = db.DB.WithContext(ctx).Where("user_id = ? AND token_sha512 = ?", userID, tokenHash).First(token).Error
	if stdErrors.Is(err, gorm.ErrRecordNotFound) {
		token, err = verifyLegacyAPIToken(ctx, userID, rawToken, tokenHash)
		if err == nil && token == nil {
			// A concurrent first use may have just stored the hash, taking the row out of the
			// legacy lookup.
			token = &entities.ApiToken{}
			err = db.DB.WithContext(ctx).Where("user_id = ? AND token_sha512 = ?", userID, tokenHash).First(token).Error
			if stdErrors.Is(err, gorm.ErrRecordNotFound) {
				token, err = nil, nil
			}
		}
	}
	if err != nil {
		return nil, fmt.Errorf("load api token: %w", err)
	}
	if token == nil || token.IsRevoked || !token.ExpiresAt.After(time.Now()) {
		return nil, nil
	}

	user := &entities.User{}
	if err := db.DB.WithContext(ctx).Where("id = ?", userID).First(user).Error; err != nil {
		if stdErrors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("load api token user: %w", err)
	}
	if CheckUserLoginAllowance(user) != nil {
		if err := RevokeApiTokensForUser(ctx, db.DB, userID); err != nil {
			return nil, fmt.Errorf("revoke api tokens of blocked user: %w", err)
		}
		return nil, nil
	}
	return &noxauth.Principal{Subject: user.ID.String(), Extra: &apiTokenPrincipal{token: token, user: user}}, nil
}

// verifyLegacyAPIToken finds a token issued before token_sha512 by its prefix and checks it
// against its bcrypt hash. On a match it stores tokenHash, so the token is found by it from then
// on and never checked against bcrypt again. nil when no such token matches.
func verifyLegacyAPIToken(ctx context.Context, userID uuid.UUID, rawToken string, tokenHash string) (*entities.ApiToken, error) {
	token := &entities.ApiToken{}
	err := db.DB.WithContext(ctx).Where("user_id = ? AND prefix = ? AND token_sha512 IS NULL", userID, rawToken[:apiTokenPrefixLength]).First(token).Error
	if stdErrors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if bcrypt.CompareHashAndPassword([]byte(token.Token), []byte(rawToken)) != nil {
		return nil, nil
	}
	if err := db.DB.WithContext(ctx).Model(&entities.ApiToken{}).Where("id = ? AND token_sha512 IS NULL", token.ID).Update("token_sha512", tokenHash).Error; err != nil {
		// The token is valid; the next request tries again.
		authLog.Printf("store api token sha512: %v", err)
	}
	return token, nil
}

func RevokeApiTokensForUser(ctx context.Context, dbConn *gorm.DB, userID uuid.UUID) error {
	if dbConn == nil {
		dbConn = db.DB
	}

	return dbConn.WithContext(ctx).Model(&entities.ApiToken{}).Where("user_id = ?", userID).Update("is_revoked", true).Error
}
