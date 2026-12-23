//go:build integration

package tests

import (
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"auth-service/internal/models"
	"auth-service/internal/repository"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var schemaSeq atomic.Int64

// authModels is the list main.go migrates at start-up.
func authModels() []any {
	return []any{
		&models.User{}, &models.Role{}, &models.UserRole{}, &models.RefreshToken{},
		&models.PasswordResetToken{}, &models.EmailVerificationToken{}, &models.OAuthAccount{},
	}
}

func integrationURL(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	return dsn
}

func openGorm(t *testing.T, dsn string) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		Logger:         logger.Default.LogMode(logger.Silent),
		TranslateError: true,
	})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	return db
}

// newSchemaDB creates a disposable PostgreSQL schema (never "public") and
// returns a connection whose search_path is that schema only. The schema is
// dropped when the test ends, so runs never collide nor leave anything behind.
func newSchemaDB(t *testing.T) (db *gorm.DB, schema string) {
	t.Helper()
	dsn := integrationURL(t)
	schema = fmt.Sprintf("it_auth_%d_%d", time.Now().UnixNano(), schemaSeq.Add(1))

	admin := openGorm(t, dsn)
	require.NoError(t, admin.Exec("CREATE SCHEMA "+schema).Error)
	t.Cleanup(func() { _ = admin.Exec("DROP SCHEMA IF EXISTS " + schema + " CASCADE").Error })

	u, err := url.Parse(dsn)
	require.NoError(t, err)
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	return openGorm(t, u.String()), schema
}

// newMigratedRepo returns a repository on a fresh, migrated schema, with the
// "user" and "admin" roles (and a "manager" one) the seeder would create.
func newMigratedRepo(t *testing.T) (repository.AuthRepository, *gorm.DB) {
	t.Helper()
	db, _ := newSchemaDB(t)
	require.NoError(t, db.AutoMigrate(authModels()...))
	repo := repository.NewAuthRepository(db)
	for _, name := range []string{"user", "admin", "manager", "livreur"} {
		require.NoError(t, repo.CreateRole(&models.Role{Name: name}))
	}
	return repo, db
}

func mustUser(t *testing.T, repo repository.AuthRepository, email string) *models.User {
	t.Helper()
	u := &models.User{Email: strings.ToLower(email), Password: "fake-bcrypt-hash"}
	require.NoError(t, repo.CreateUser(u))
	return u
}
