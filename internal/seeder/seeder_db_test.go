package seeder

import (
	"auth-service/internal/models"
	"auth-service/internal/services"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func testDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.User{}, &models.Role{}, &models.UserRole{}))
	return db
}

func franchiseStub(t *testing.T) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"id":"rid-rep","slug":"default"},{"id":"rid-mont","slug":"montparnasse"}]`))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FRANCHISE_SERVICE_URL", srv.URL)
}

func TestSeed_CreatesRolesAndDemoUsers_ThenIsIdempotent(t *testing.T) {
	franchiseStub(t)
	t.Setenv("ENV", "development")
	db := testDB(t)

	require.NoError(t, Seed(db))

	var roles, users, links int64
	db.Model(&models.Role{}).Count(&roles)
	db.Model(&models.User{}).Count(&users)
	db.Model(&models.UserRole{}).Count(&links)
	assert.EqualValues(t, 5, roles)
	assert.EqualValues(t, 5, users)
	assert.EqualValues(t, 5, links)

	var manager models.User
	require.NoError(t, db.Where("email = ?", "manager@example.com").First(&manager).Error)
	require.NotNil(t, manager.TenantID)
	assert.Equal(t, "rid-rep", *manager.TenantID)
	assert.True(t, manager.IsEmailVerified)
	assert.NotEqual(t, "Manager123!", manager.Password, "the password must be stored hashed")

	require.NoError(t, Seed(db))
	db.Model(&models.User{}).Count(&users)
	db.Model(&models.UserRole{}).Count(&links)
	assert.EqualValues(t, 5, users)
	assert.EqualValues(t, 5, links)
}

func TestSeed_ProductionSeedsNoDemoAccount(t *testing.T) {
	franchiseStub(t)
	for _, k := range []string{"ADMIN_EMAIL", "ADMIN_PASSWORD", "SEED_DEMO_USERS"} {
		t.Setenv(k, "")
	}
	t.Setenv("ENV", "production")
	db := testDB(t)
	require.NoError(t, Seed(db))
	var users int64
	db.Model(&models.User{}).Count(&users)
	assert.EqualValues(t, 0, users)
}

func TestSeedUsers_ReconcilesExistingAccount(t *testing.T) {
	t.Setenv("ENV", "development")
	db := testDB(t)
	roles, err := seedDefaultRoles(db)
	require.NoError(t, err)

	stale := "ghost"
	require.NoError(t, db.Create(&models.User{Email: "manager@example.com", Password: "x", TenantID: &stale}).Error)
	require.NoError(t, seedUsers(db, nil, roles))

	var u models.User
	require.NoError(t, db.Where("email = ?", "manager@example.com").First(&u).Error)
	var n int64
	db.Model(&models.UserRole{}).Where("user_id = ?", u.ID).Count(&n)
	assert.EqualValues(t, 1, n, "the missing role is attached to the existing account")
}

func TestSeedDefaultRoles_ExistingRolesKept(t *testing.T) {
	db := testDB(t)
	_, err := seedDefaultRoles(db)
	require.NoError(t, err)
	roles, err := seedDefaultRoles(db)
	require.NoError(t, err)
	assert.Len(t, roles, 5)
	var n int64
	db.Model(&models.Role{}).Count(&n)
	assert.EqualValues(t, 5, n)
}

func TestSeedDefaultRoles_DatabaseError(t *testing.T) {
	db := gormWithoutTables(t)
	_, err := seedDefaultRoles(db)
	assert.Error(t, err)
	assert.Error(t, Seed(db))
}

func gormWithoutTables(t *testing.T) *gorm.DB {
	t.Helper()
	franchiseStub(t)
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	return db
}

func TestEnsureTenant(t *testing.T) {
	db := testDB(t)
	old := "gone"
	u := models.User{Email: "t@t.t", Password: "x", TenantID: &old}
	require.NoError(t, db.Create(&u).Error)
	expected := "rid-rep"
	known := map[string]services.Restaurant{"default": {ID: "rid-rep"}}

	changed, err := ensureTenant(db, &u, nil, &expected)
	assert.NoError(t, err)
	assert.False(t, changed, "nothing is touched when franchise-service did not answer")

	changed, err = ensureTenant(db, &u, known, nil)
	assert.NoError(t, err)
	assert.False(t, changed)

	changed, err = ensureTenant(db, &u, known, &expected)
	assert.NoError(t, err)
	assert.True(t, changed, "a dangling tenant is repaired")

	changed, err = ensureTenant(db, &u, known, &expected)
	assert.NoError(t, err)
	assert.False(t, changed, "a valid tenant is left alone")

	same := "other"
	u.TenantID = &same
	changed, _ = ensureTenant(db, &u, known, &same)
	assert.False(t, changed)
}

func TestEnsureRole(t *testing.T) {
	db := testDB(t)
	roles, err := seedDefaultRoles(db)
	require.NoError(t, err)
	u := models.User{Email: "r@r.r", Password: "x"}
	require.NoError(t, db.Create(&u).Error)

	added, err := ensureRole(db, &u, roles, "admin")
	assert.NoError(t, err)
	assert.True(t, added)
	added, err = ensureRole(db, &u, roles, "admin")
	assert.NoError(t, err)
	assert.False(t, added)
	added, err = ensureRole(db, &u, roles, "nonexistent")
	assert.NoError(t, err)
	assert.False(t, added)
}
