// Package authtest sets up what the auth code needs in tests, for any package to use.
package authtest

import (
	"database/sql"
	"regexp"
	"testing"

	"ruehrstaat-backend/cache"
	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"

	miniredis "github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	sqlite3 "github.com/mattn/go-sqlite3"
	"github.com/redis/go-redis/v9"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// sqliteDriver is SQLite with Postgres' regexp_replace, which the email lookups use.
const sqliteDriver = "sqlite3_authtest"

func init() {
	sql.Register(sqliteDriver, &sqlite3.SQLiteDriver{ConnectHook: func(conn *sqlite3.SQLiteConn) error {
		// Only the 'g' form is used: replace every match.
		return conn.RegisterFunc("regexp_replace", func(source, pattern, replacement, _ string) (string, error) {
			re, err := regexp.Compile(pattern)
			if err != nil {
				return "", err
			}
			return re.ReplaceAllString(source, replacement), nil
		}, true)
	}})
}

// Setup gives a test an in-memory database with the auth tables, a fresh Redis, the token
// secret and one activated user. Everything is restored when the test ends.
func Setup(t *testing.T) *entities.User {
	t.Helper()
	gin.SetMode(gin.TestMode)
	t.Setenv("JWT_IDENTITY_SECRET", "12345678901234567890123456789012")
	t.Setenv("FRONTEND_URL", "https://app.example")
	t.Setenv("BACKEND_URL", "https://api.example")

	server, err := miniredis.Run()
	if err != nil {
		t.Fatalf("failed to start miniredis: %v", err)
	}
	previousRedis := cache.Redis
	cache.Redis = redis.NewClient(&redis.Options{Addr: server.Addr()})

	database, err := gorm.Open(sqlite.New(sqlite.Config{DriverName: sqliteDriver, DSN: "file:" + uuid.NewString() + "?mode=memory&cache=shared"}), &gorm.Config{})
	if err != nil {
		t.Fatalf("failed to open sqlite database: %v", err)
	}
	previousDB := db.DB
	db.DB = database

	for _, statement := range []string{
		"CREATE TABLE users (id TEXT PRIMARY KEY, email TEXT NOT NULL DEFAULT '', password TEXT NOT NULL DEFAULT '', cmdr_name TEXT, is_activated BOOLEAN NOT NULL, is_banned BOOLEAN NOT NULL, is_admin BOOLEAN NOT NULL DEFAULT false, otp_active BOOLEAN NOT NULL DEFAULT false, otp_verified BOOLEAN NOT NULL DEFAULT false, otp_secret TEXT, otp_backup_codes TEXT NOT NULL DEFAULT '{}', discord_id TEXT UNIQUE, discord_name TEXT, created_at DATETIME, updated_at DATETIME, deleted_at DATETIME)",
		"CREATE TABLE refresh_tokens (id TEXT PRIMARY KEY, user_id TEXT NOT NULL, token TEXT NOT NULL DEFAULT '', token_hash TEXT, is_revoked BOOLEAN NOT NULL DEFAULT false, created_at DATETIME, updated_at DATETIME, last_used_at DATETIME, expires_at DATETIME NOT NULL, auth_time DATETIME, client_ip TEXT, user_agent TEXT, device_name TEXT, country TEXT, region TEXT, city TEXT, session_type TEXT NOT NULL DEFAULT 'browser', amr TEXT, previous_token_hash TEXT)",
		"CREATE TABLE consumed_refresh_tokens (token_hash TEXT PRIMARY KEY, session_id TEXT NOT NULL, consumed_at DATETIME NOT NULL, expires_at DATETIME NOT NULL)",
	} {
		if err := database.Exec(statement).Error; err != nil {
			t.Fatalf("failed to create test table with %q: %v", statement, err)
		}
	}

	user := &entities.User{ID: uuid.New(), CmdrName: "Test Cmdr", IsActivated: true}
	if err := database.Exec("INSERT INTO users (id, cmdr_name, is_activated, is_banned) VALUES (?, ?, true, false)", user.ID, user.CmdrName).Error; err != nil {
		t.Fatalf("failed to insert user: %v", err)
	}

	t.Cleanup(func() {
		if sqlDB, err := database.DB(); err == nil {
			_ = sqlDB.Close()
		}
		db.DB = previousDB
		_ = cache.Redis.Close()
		cache.Redis = previousRedis
		server.Close()
	})

	return user
}
