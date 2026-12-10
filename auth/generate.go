package auth

import (
	"log"
	"os"
	"time"

	"ruehrstaat-backend/errors"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

func generateCustomToken(subject string, aud string, hoursExp int) (string, *errors.RstError) {
	currTime := time.Now().Unix()
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"iss": "Ruehrstaat Auth",
		"aud": aud,
		"sub": subject,
		"exp": time.Now().Add(time.Hour * time.Duration(hoursExp)).Unix(),
		"iat": currTime,
		"nbf": currTime,
		"jti": uuid.New().String(),
	})

	val, err := token.SignedString([]byte(getIdentityTokenSecret()))
	if err != nil {
		return "", errors.NewFromError(err)
	}
	return val, nil
}

func getIdentityTokenSecret() string {
	secret, ok := os.LookupEnv("JWT_IDENTITY_SECRET")
	if !ok {
		log.Println("FATAL: JWT_IDENTITY_SECRET environment variable is not set")
		panic("JWT_IDENTITY_SECRET is required for secure token generation")
	}

	if len(secret) < 32 {
		log.Println("FATAL: JWT_IDENTITY_SECRET is too short (minimum 32 characters)")
		panic("JWT_IDENTITY_SECRET must be at least 32 characters long")
	}

	return secret
}
