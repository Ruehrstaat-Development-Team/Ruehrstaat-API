package auth

import (
	"context"
	"unicode"

	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"
	"ruehrstaat-backend/services/user_service"

	noxauth "github.com/sevenitynet/octanox/auth"
	"gorm.io/gorm"
)

// BcryptCost is the cost of the bcrypt hashes stored before passwords moved to Argon2id.
const BcryptCost = 12

// passwords hashes new passwords with Argon2id (up to noxauth.MaxArgon2PasswordBytes) and still
// verifies the stored bcrypt hashes. Its decoy for unknown accounts is a bcrypt check at their
// cost, so while bcrypt hashes exist an unknown email takes as long as a wrong password.
var passwords = func() *noxauth.PasswordHasher {
	hasher, err := noxauth.NewPasswordHasher(noxauth.PasswordHasherConfig{DecoyAlgorithm: noxauth.PasswordAlgBcrypt, BcryptCost: BcryptCost})
	if err != nil {
		panic(err)
	}
	return hasher
}()

// hashSlots caps concurrent password hashing: every Argon2id hash takes 64 MiB, so a burst of
// login attempts could otherwise take as much memory as it likes.
var hashSlots = make(chan struct{}, 4)

func hashPassword(password string) (string, error) {
	hashSlots <- struct{}{}
	defer func() { <-hashSlots }()
	return passwords.Hash(password)
}

func verifyPassword(password string, hash string) (bool, error) {
	hashSlots <- struct{}{}
	defer func() { <-hashSlots }()
	return passwords.Verify(password, hash)
}

func validatePasswordStrength(password string) *errors.RstError {
	if len(password) < 10 || len(password) > noxauth.MaxArgon2PasswordBytes {
		return ErrPasswordTooWeak
	}

	var hasUpper, hasLower, hasNumber, hasSpecial bool
	for _, c := range password {
		switch {
		case unicode.IsUpper(c):
			hasUpper = true
		case unicode.IsLower(c):
			hasLower = true
		case unicode.IsNumber(c):
			hasNumber = true
		case unicode.IsPunct(c) || unicode.IsSymbol(c):
			hasSpecial = true
		}
	}

	if !hasUpper || !hasLower || !hasNumber || !hasSpecial {
		return ErrPasswordTooWeak
	}

	return nil
}

// checkPassword reports whether password is the user's. A hash that is due for an upgrade (every
// bcrypt hash) is replaced by an Argon2id one, unless the password changed in the meantime; a
// failed upgrade does not fail the check.
func checkPassword(ctx context.Context, user *entities.User, password string) (bool, error) {
	needsRehash, err := verifyPassword(password, user.Password)
	if err != nil {
		// Wrong, too long (also more than 72 bytes against a bcrypt hash) or an unreadable hash.
		return false, nil
	}
	if !needsRehash {
		return true, nil
	}

	hash, err := hashPassword(password)
	if err != nil {
		return true, err
	}
	upgraded := false
	err = user_service.WithLockedUser(ctx, db.DB, user.ID, func(tx *gorm.DB, lockedUser *entities.User) error {
		if lockedUser.Password != user.Password {
			return nil
		}
		lockedUser.Password = hash
		upgraded = true
		return user_service.SaveUserColumns(ctx, tx, lockedUser, "Password")
	})
	if err != nil {
		return true, err
	}
	if upgraded {
		user.Password = hash
	}
	return true, nil
}
