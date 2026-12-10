package auth

import (
	stdErrors "errors"
	"ruehrstaat-backend/errors"
	"strings"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

type decodedToken struct {
	Subject   uuid.UUID
	ExpiresAt int64
}

// decodeToken verifies the purpose tokens (activation, password reset, email change).
func decodeToken(secret string, tokenString string, expectedAudience string) (*decodedToken, *errors.RstError) {
	token, err := jwt.Parse(tokenString, func(token *jwt.Token) (interface{}, error) {
		if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, stdErrors.New(ErrInvalidSigningMethod.String())
		}

		return []byte(secret), nil
	})

	if err != nil {
		if stdErrors.Is(err, jwt.ErrTokenInvalidAudience) {
			return nil, ErrInvalidAudience
		}
		if stdErrors.Is(err, jwt.ErrTokenInvalidClaims) || stdErrors.Is(err, jwt.ErrInvalidType) || stdErrors.Is(err, jwt.ErrTokenInvalidSubject) || stdErrors.Is(err, jwt.ErrTokenInvalidId) {
			return nil, ErrInvalidToken
		}
		return nil, errors.NewFromError(err)
	}

	if claims, ok := token.Claims.(jwt.MapClaims); ok && token.Valid {
		if expectedAudience != "" {
			aud, err := claims.GetAudience()
			if err != nil || !audienceContains(aud, expectedAudience) {
				return nil, ErrInvalidAudience
			}
		}

		subjectClaim, err := claims.GetSubject()
		if err != nil || strings.TrimSpace(subjectClaim) == "" {
			return nil, ErrInvalidToken
		}

		expirationClaim, err := claims.GetExpirationTime()
		if err != nil || expirationClaim == nil {
			return nil, ErrInvalidToken
		}

		subject, err := uuid.Parse(subjectClaim)
		if err != nil {
			return nil, ErrInvalidToken
		}

		return &decodedToken{
			Subject:   subject,
			ExpiresAt: expirationClaim.Unix(),
		}, nil
	} else {
		return nil, ErrInvalidToken
	}
}

func audienceContains(audiences []string, expected string) bool {
	for _, audience := range audiences {
		if audience == expected {
			return true
		}
	}

	return false
}
