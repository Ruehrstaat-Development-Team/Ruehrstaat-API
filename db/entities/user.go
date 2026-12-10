package entities

import (
	"strings"
	"time"
	"unicode/utf8"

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
	CmdrName string    `gorm:"type:varchar(255);not null"`
	Password string    `gorm:"type:varchar(255);not null"`
	IsAdmin  bool      `gorm:"type:boolean;default:false;index"`
	// Editors write information documents and moderate the gallery, like admins, without the other admin rights.
	IsEditor bool `gorm:"type:boolean;not null;default:false;index"`

	// The user's other Elite accounts: squadron members play several to run more carriers. The
	// desktop app uploads the journals of these commanders as well as CmdrName's.
	AltCmdrNames pq.StringArray `gorm:"type:text[];not null;default:ARRAY[]::text[]"`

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

// MaxAltCmdrNames is how many other Elite accounts a user may list.
const MaxAltCmdrNames = 10

// trimCommander drops the spaces around a commander name and the game's "CMDR" title in front.
func trimCommander(name string) string {
	name = strings.TrimSpace(name)
	if len(name) > 5 && strings.EqualFold(name[:5], "cmdr ") {
		name = strings.TrimSpace(name[5:])
	}
	return name
}

// commanderKey is how commander names compare: Elite treats them case-insensitively.
func commanderKey(name string) string {
	return strings.ToLower(trimCommander(name))
}

// HasCommander reports whether name, as the game's journal writes it, is one of the user's
// commanders: the main one or one of the others.
func (u *User) HasCommander(name string) bool {
	key := commanderKey(name)
	if key == "" {
		return false
	}
	if commanderKey(u.CmdrName) == key {
		return true
	}
	for _, alt := range u.AltCmdrNames {
		if commanderKey(alt) == key {
			return true
		}
	}
	return false
}

// AltCmdrNameList returns the other commanders, never nil, for JSON.
func (u *User) AltCmdrNameList() []string {
	if u.AltCmdrNames == nil {
		return []string{}
	}
	return u.AltCmdrNames
}

// CleanAltCmdrNames trims the names and drops empty ones, repeats and the main commander. ok
// is false when a name is longer than 64 characters or more than MaxAltCmdrNames remain.
func CleanAltCmdrNames(main string, names []string) (clean []string, ok bool) {
	clean = []string{}
	seen := map[string]bool{commanderKey(main): true}
	for _, name := range names {
		name = trimCommander(name)
		key := strings.ToLower(name)
		if key == "" || seen[key] {
			continue
		}
		if utf8.RuneCountInString(name) > 64 {
			return nil, false
		}
		seen[key] = true
		clean = append(clean, name)
	}
	return clean, len(clean) <= MaxAltCmdrNames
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
	// How the session was authenticated (octanox AMR, e.g. "pwd", "otp"); NULL for older sessions.
	AMR pq.StringArray `gorm:"type:text[]"`
	// Hash of the refresh token this one replaced; presented within the grace period it is
	// refused as a refresh race, not a replay. Older ones are in consumed_refresh_tokens.
	PreviousTokenHash *string `gorm:"type:text;index"`
}

// ConsumedRefreshToken is a refresh token a rotation replaced. Presenting it again is a replay
// until ExpiresAt, the session's expiry after that rotation (the token cannot outlive it).
type ConsumedRefreshToken struct {
	TokenHash  string    `gorm:"type:text;primaryKey"`
	SessionID  uuid.UUID `gorm:"type:uuid;not null;index"`
	ConsumedAt time.Time `gorm:"not null"`
	ExpiresAt  time.Time `gorm:"not null;index"`
}

const (
	SessionTypeBrowser = "browser"
	// A linked desktop app. Bearer-only, refreshed with a body token, and accepted only by
	// the routes that opt in (the carrier connector and a few reads).
	SessionTypeDesktop = "desktop"
)

type Fido2Login struct {
	UserID      uuid.UUID `gorm:"type:uuid;not null;constraint:OnUpdate:CASCADE,OnDelete:CASCADE;primaryKey" json:"user_id"`
	DisplayName string    `gorm:"type:varchar(255);not null;primaryKey" json:"display_name"`
	Name        string    `gorm:"type:varchar(255);not null" json:"name"`
	Data        string    `gorm:"type:text;not null" json:"data"`
	// Hex SHA-256 of the credential ID (octanox webauthn.HashCredentialID). NULL until the
	// startup backfill has read the stored credential.
	CredentialIDHash *string `gorm:"type:varchar(64);uniqueIndex" json:"credential_id_hash"`
	SignCount        uint32  `gorm:"not null;default:0" json:"sign_count"`
	// COSE algorithm of the public key; 0 when unknown.
	Algorithm int  `gorm:"type:integer;not null;default:0" json:"algorithm"`
	Disabled  bool `gorm:"not null;default:false" json:"disabled"`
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
