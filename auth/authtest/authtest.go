// Package authtest sets up what the auth code needs in tests, for any package to use.
package authtest

import (
	"testing"

	"ruehrstaat-backend/cache"
	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"

	miniredis "github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// Setup gives a test an in-memory database with the auth tables, a fresh Redis, the token
// secrets and one activated user. Everything is restored when the test ends.
func Setup(t *testing.T) *entities.User {
	t.Helper()
	gin.SetMode(gin.TestMode)
	t.Setenv("JWT_IDENTITY_SECRET", "12345678901234567890123456789012")
	t.Setenv("JWT_REFRESH_SECRET", "abcdefghijabcdefghijabcdefghij12")
	t.Setenv("FRONTEND_URL", "https://app.example")
	t.Setenv("BACKEND_URL", "https://api.example")

	server, err := miniredis.Run()
	if err != nil {
		t.Fatalf("failed to start miniredis: %v", err)
	}
	previousRedis := cache.Redis
	cache.Redis = redis.NewClient(&redis.Options{Addr: server.Addr()})

	database, err := gorm.Open(sqlite.Open("file:"+uuid.NewString()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("failed to open sqlite database: %v", err)
	}
	previousDB := db.DB
	db.DB = database

	for _, statement := range []string{
		"CREATE TABLE users (id TEXT PRIMARY KEY, nickname TEXT, cmdr_name TEXT, is_activated BOOLEAN NOT NULL, is_banned BOOLEAN NOT NULL, is_admin BOOLEAN NOT NULL DEFAULT false, deleted_at DATETIME)",
		"CREATE TABLE refresh_tokens (id TEXT PRIMARY KEY, user_id TEXT NOT NULL, token TEXT NOT NULL DEFAULT '', token_hash TEXT, is_revoked BOOLEAN NOT NULL DEFAULT false, created_at DATETIME, updated_at DATETIME, last_used_at DATETIME, expires_at DATETIME NOT NULL, auth_time DATETIME, client_ip TEXT, user_agent TEXT, device_name TEXT, country TEXT, region TEXT, city TEXT, session_type TEXT NOT NULL DEFAULT 'browser')",
		"CREATE TABLE access_token_jtis (id TEXT PRIMARY KEY, user_id TEXT NOT NULL, session_id TEXT NOT NULL, jti_hash TEXT NOT NULL, expires_at DATETIME NOT NULL, created_at DATETIME)",
	} {
		if err := database.Exec(statement).Error; err != nil {
			t.Fatalf("failed to create test table with %q: %v", statement, err)
		}
	}

	user := &entities.User{ID: uuid.New(), Nickname: "Tester", CmdrName: "Test Cmdr", IsActivated: true}
	if err := database.Exec("INSERT INTO users (id, nickname, cmdr_name, is_activated, is_banned) VALUES (?, ?, ?, true, false)", user.ID, user.Nickname, user.CmdrName).Error; err != nil {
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
