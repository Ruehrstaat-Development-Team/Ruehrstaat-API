package auth

import (
	"context"
	stdErrors "errors"
	"strings"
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
// verifies the stored bcrypt hashes. Verify(password, "") is a bcrypt decoy check at their cost.
var passwords = newPasswordHasher(noxauth.PasswordAlgBcrypt)

// argon2Decoy only serves Verify(password, ""): a decoy check that costs one Argon2id verification.
var argon2Decoy = newPasswordHasher(noxauth.PasswordAlgArgon2id)

func newPasswordHasher(decoy noxauth.PasswordAlg) *noxauth.PasswordHasher {
	hasher, err := noxauth.NewPasswordHasher(noxauth.PasswordHasherConfig{DecoyAlgorithm: decoy, BcryptCost: BcryptCost})
	if err != nil {
		panic(err)
	}
	return hasher
}

// hashSlots caps concurrent password hashing: every Argon2id hash takes 64 MiB, so a burst of
// login attempts could otherwise take as much memory as it likes. It covers bcrypt and both
// hashers together; octanox's own Argon2id cap per hasher (4) is never smaller, so it never
// blocks a caller holding a slot here.
var hashSlots = make(chan struct{}, 4)

func hashPassword(password string) (string, error) {
	hashSlots <- struct{}{}
	defer func() { <-hashSlots }()
	return passwords.Hash(password)
}

// verifyPassword checks password against hash. Every failed check costs one bcrypt and one
// Argon2id verification, whether the account is unknown (hash ""), still on bcrypt or migrated,
// so the time of a failed login tells nothing about the account. A password too long for any
// hash fails at once for every account alike.
func verifyPassword(password string, hash string) (bool, error) {
	hashSlots <- struct{}{}
	defer func() { <-hashSlots }()
	needsRehash, err := passwords.Verify(password, hash)
	if err != nil && !stdErrors.Is(err, noxauth.ErrPasswordTooLong) {
		// The check ran Argon2id for an Argon2id hash and bcrypt otherwise (a bcrypt hash or the
		// decoy for ""); add the other one.
		decoy := argon2Decoy
		if strings.HasPrefix(hash, "$argon2id$") {
			decoy = passwords
		}
		decoyCheck(decoy, password)
	}
	return needsRehash, err
}

// decoyCheck runs a decoy verification; a variable so tests can count them.
var decoyCheck = func(decoy *noxauth.PasswordHasher, password string) {
	_, _ = decoy.Verify(password, "")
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
