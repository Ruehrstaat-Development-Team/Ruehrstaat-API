package entities

import (
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

// API tokens for users.
type ApiToken struct {
	ID        uuid.UUID `gorm:"type:uuid;default:uuid_generate_v4();primaryKey"`
	UserID    uuid.UUID `gorm:"type:uuid;not null;index"`
	IsRevoked bool      `gorm:"type:boolean;not null;default:false"`
	ExpiresAt time.Time `gorm:"type:timestamp with time zone;not null;default:now() + interval '1 year'"`
	Prefix    string    `gorm:"type:varchar(255);not null;default:'';index"`
	// bcrypt hash of the token.
	Token string `gorm:"type:varchar(255);not null;default:''"`
	// Hex SHA-512 of the token (util.HashToken), what tokens are looked up by. NULL until the
	// token's first use after this column was added, which checks the bcrypt hash once.
	TokenSHA512 *string `gorm:"column:token_sha512;type:varchar(128);index"`

	// Access rights
	HasFullReadAccess  bool `gorm:"type:boolean;not null;default:false"`
	HasFullWriteAccess bool `gorm:"type:boolean;not null;default:false"`

	// Carrier Access: carrier IDs. pq.StringArray, as database/sql cannot scan a uuid[] into
	// []uuid.UUID.
	HasReadAccessTo  pq.StringArray `gorm:"type:uuid[];not null;default:'{}'"`
	HasWriteAccessTo pq.StringArray `gorm:"type:uuid[];not null;default:'{}'"`
}

func (t *ApiToken) HasReadAccessToCarrier(carrierId uuid.UUID) bool {
	if t.HasFullReadAccess {
		return true
	}
	return slices.Contains(t.HasReadAccessTo, carrierId.String())
}

func (t *ApiToken) HasWriteAccessToCarrier(carrierId uuid.UUID) bool {
	if t.HasFullWriteAccess {
		return true
	}
	return slices.Contains(t.HasWriteAccessTo, carrierId.String())
}
