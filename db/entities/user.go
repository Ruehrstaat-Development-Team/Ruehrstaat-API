package entities

import (
	"time"

	"ruehrstaat-backend/util"

	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/google/uuid"
	jsoniter "github.com/json-iterator/go"
	"github.com/lib/pq"
	"gorm.io/gorm"
)

type SquadronRank string

const (
	SquadronRankRuehrer      SquadronRank = "ruehrer"
	SquadronRankVizeRuehrer  SquadronRank = "vize-ruehrer"
	SquadronRankLoeffler     SquadronRank = "loeffler"
	SquadronRankBruehwuerfel SquadronRank = "bruehwuerfel"
	SquadronRankBrei         SquadronRank = "brei"
	SquadronRankNone         SquadronRank = "none"
)

// SquadronRanks lists every valid rank, highest first; `none` means not a squadron member.
var SquadronRanks = []SquadronRank{
	SquadronRankRuehrer,
	SquadronRankVizeRuehrer,
	SquadronRankLoeffler,
	SquadronRankBruehwuerfel,
	SquadronRankBrei,
	SquadronRankNone,
}

func IsValidSquadronRank(rank SquadronRank) bool {
	for _, r := range SquadronRanks {
		if r == rank {
			return true
		}
	}
	return false
}

type User struct {
	gorm.Model
	// Basic user information
	ID       uuid.UUID `gorm:"type:uuid;default:uuid_generate_v4();primaryKey"`
	Email    string    `gorm:"type:varchar(255);unique;not null;index"`
	Nickname string    `gorm:"type:varchar(255);not null"`
	CmdrName string    `gorm:"type:varchar(255);not null"`
	Password string    `gorm:"type:varchar(255);not null"`
	IsAdmin  bool      `gorm:"type:boolean;default:false;index"`
	// Editors write information documents and moderate the gallery, like admins, without the other admin rights.
	IsEditor bool `gorm:"type:boolean;not null;default:false;index"`

	Locale string `gorm:"type:varchar(2);default:en"`

	// user banned
	IsBanned bool `gorm:"type:boolean;default:false"`

	// activation
	IsActivated        bool    `gorm:"type:boolean;default:false"`
	ActivationToken    *string `gorm:"type:text"`
	PasswordResetToken *string `gorm:"type:text"`

	//email change
	EmailChangeToken *string `gorm:"type:text"`
	NewEmail         *string `gorm:"type:varchar(255)"`

	// 2FA
	OtpActive      bool           `gorm:"type:boolean;default:false"`
	OtpVerified    bool           `gorm:"type:boolean;default:false"`
	OtpSecret      *string        `gorm:"type:varchar(255)"`
	OtpBackupCodes pq.StringArray `gorm:"type:text[];not null;default:ARRAY[]::text[]"`
	DiscordId      *string        `gorm:"type:text;index;unique"`
	DiscordName    *string        `gorm:"type:text"`
	RefreshTokens  []RefreshToken
	Fido2Login     []Fido2Login

	// Squadron Membership
	IsSquadronMember bool         `gorm:"type:boolean;default:false;index"`
	SquadronRank     SquadronRank `gorm:"type:varchar(255);default:none"`
}

// BeforeSave derives membership from the rank. A new user's rank is still empty here (the column default
// applies only in the database), and empty means no rank.
func (u *User) BeforeSave(tx *gorm.DB) (err error) {
	if u.SquadronRank == "" {
		u.SquadronRank = SquadronRankNone
	}
	u.IsSquadronMember = u.SquadronRank != SquadronRankNone
	return nil
}

func GetCommanderSquadronRankSortingOrder() string {
	return "CASE squadron_rank " +
		"WHEN 'ruehrer' THEN 1 " +
		"WHEN 'vize-ruehrer' THEN 2 " +
		"WHEN 'loeffler' THEN 3 " +
		"WHEN 'bruehwuerfel' THEN 4 " +
		"WHEN 'brei' THEN 5 " +
		"ELSE 6 END, cmdr_name ASC"
}

type UsersBySquadronRank struct {
	SquadronRank SquadronRank
	Users        []User
}

// IsStaff reports whether the user may write information documents and moderate the gallery.
func (u *User) IsStaff() bool {
	return u.IsAdmin || u.IsEditor
}

// CanSeeMembersContent reports whether the user may read content meant for squadron members.
func (u *User) CanSeeMembersContent() bool {
	return u.IsSquadronMember || u.IsStaff()
}

// Whether the user has two factor authentication enabled and verified.
func (u *User) HasTwoFactor() bool {
	return u.OtpActive && u.OtpVerified
}

type RefreshToken struct {
	ID          uuid.UUID `gorm:"type:uuid;default:uuid_generate_v4();primaryKey"`
	UserID      uuid.UUID `gorm:"type:uuid;not null;constraint:OnUpdate:CASCADE,OnDelete:CASCADE;index"`
	Token       string    `gorm:"type:text;not null;index"`
	TokenHash   string    `gorm:"type:text;index"`
	IsRevoked   bool      `gorm:"type:boolean;default:false;index"`
	CreatedAt   time.Time
	UpdatedAt   time.Time
	LastUsedAt  *time.Time
	ExpiresAt   time.Time `gorm:"index"`
	AuthTime    time.Time `gorm:"type:timestamp;not null;default:now()"`
	ClientIP    string    `gorm:"type:varchar(64)"`
	UserAgent   string    `gorm:"type:text"`
	DeviceName  *string   `gorm:"type:varchar(255)"`
	Country     *string   `gorm:"type:varchar(128)"`
	Region      *string   `gorm:"type:varchar(128)"`
	City        *string   `gorm:"type:varchar(128)"`
	SessionType string    `gorm:"type:varchar(32);not null;default:'browser'"`
}

const (
	SessionTypeBrowser = "browser"
	SessionTypeService = "service"
	// A linked desktop app. Bearer-only, refreshed with a body token, and accepted only by
	// the routes that opt in (the carrier connector and a few reads).
	SessionTypeDesktop = "desktop"
)

type Fido2Login struct {
	UserID      uuid.UUID `gorm:"type:uuid;not null;constraint:OnUpdate:CASCADE,OnDelete:CASCADE;primaryKey" json:"user_id"`
	DisplayName string    `gorm:"type:varchar(255);not null;primaryKey" json:"display_name"`
	Name        string    `gorm:"type:varchar(255);not null" json:"name"`
	Data        string    `gorm:"type:text;not null" json:"data"`
}

func (u *Fido2Login) WebAuthnID() []byte {
	return []byte(u.UserID.String() + ":" + u.DisplayName)
}

func (u *Fido2Login) WebAuthnName() string {
	return u.DisplayName
}

func (u *Fido2Login) WebAuthnDisplayName() string {
	return u.Name
}

func (u *Fido2Login) WebAuthnCredentials() []webauthn.Credential {
	cred := &webauthn.Credential{}

	data, err := util.FidoDecryptString(u.Data)
	if err != nil {
		return nil
	}

	err = jsoniter.UnmarshalFromString(data, cred)
	if err != nil {
		return nil
	}

	return []webauthn.Credential{*cred}
}

func (u *Fido2Login) WebAuthnIcon() string {
	return ""
}
