package tests

import (
	"auth-service/internal/models"
	"auth-service/internal/repository"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// isolatedRepo gives each test its own in-memory database.
func isolatedRepo(t *testing.T) (repository.AuthRepository, *gorm.DB) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.User{}, &models.Role{}, &models.UserRole{}, &models.RefreshToken{},
		&models.EmailVerificationToken{}, &models.PasswordResetToken{}, &models.OAuthAccount{}))
	return repository.NewAuthRepository(db), db
}

func TestRepository_Roles(t *testing.T) {
	repo, _ := isolatedRepo(t)
	require.NoError(t, repo.CreateRole(&models.Role{Name: "Chef Cuisine"}))
	require.NoError(t, repo.CreateRole(&models.Role{Name: "admin"}))

	bySlug, err := repo.FindRoleBySlug("chef-cuisine")
	require.NoError(t, err)
	assert.Equal(t, "Chef Cuisine", bySlug.Name)

	byName, err := repo.FindRoleByName("admin")
	require.NoError(t, err)
	byID, err := repo.FindRoleByID(byName.ID)
	require.NoError(t, err)
	assert.Equal(t, "admin", byID.Slug)

	_, err = repo.FindRoleBySlug("nope")
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = repo.FindRoleByName("nope")
	assert.Error(t, err)
	_, err = repo.FindRoleByID(999)
	assert.Error(t, err)

	all, err := repo.GetAllRoles()
	require.NoError(t, err)
	assert.Len(t, all, 2)
}

func TestRepository_AssignAndRemoveRoles(t *testing.T) {
	repo, _ := isolatedRepo(t)
	u := &models.User{Email: "a@b.co", Password: "h"}
	require.NoError(t, repo.CreateUser(u))
	role := &models.Role{Name: "livreur"}
	require.NoError(t, repo.CreateRole(role))

	require.NoError(t, repo.AssignRoleToUser(u.ID, role.ID))
	roles, err := repo.GetUserRoles(u.ID)
	require.NoError(t, err)
	require.Len(t, roles, 1)
	assert.Equal(t, "livreur", roles[0].Slug)

	require.NoError(t, repo.RemoveRoleFromUser(u.ID, role.ID))
	roles, _ = repo.GetUserRoles(u.ID)
	assert.Empty(t, roles)

	_, err = repo.GetUserRoles("unknown")
	assert.Error(t, err)
}

func TestRepository_SetUserAccessReplacesRoleAndRevokesSessions(t *testing.T) {
	repo, db := isolatedRepo(t)
	u := &models.User{Email: "a@b.co", Password: "h"}
	require.NoError(t, repo.CreateUser(u))
	oldRole, newRole := &models.Role{Name: "user"}, &models.Role{Name: "manager"}
	require.NoError(t, repo.CreateRole(oldRole))
	require.NoError(t, repo.CreateRole(newRole))
	require.NoError(t, repo.AssignRoleToUser(u.ID, oldRole.ID))
	require.NoError(t, repo.CreateRefreshToken(&models.RefreshToken{UserID: u.ID, Token: "t1", ExpiresAt: time.Now().Add(time.Hour)}))

	shop := "11111111-1111-1111-1111-111111111111"
	require.NoError(t, repo.SetUserAccess(u.ID, newRole.ID, &shop))

	roles, _ := repo.GetUserRoles(u.ID)
	require.Len(t, roles, 1)
	assert.Equal(t, "manager", roles[0].Slug)
	got, _ := repo.FindUserByID(u.ID)
	require.NotNil(t, got.TenantID)
	assert.Equal(t, shop, *got.TenantID)
	_, err := repo.GetRefreshToken("t1")
	assert.Error(t, err, "sessions are revoked so the change applies at once")

	require.NoError(t, repo.SetUserAccess(u.ID, newRole.ID, nil))
	got, _ = repo.FindUserByID(u.ID)
	assert.Nil(t, got.TenantID)
	_ = db
}

func TestRepository_UserLookups(t *testing.T) {
	repo, _ := isolatedRepo(t)
	shop := "11111111-1111-1111-1111-111111111111"
	require.NoError(t, repo.CreateUser(&models.User{Email: "global@b.co", Password: "h"}))
	require.NoError(t, repo.CreateUser(&models.User{Email: "staff@b.co", Password: "h", TenantID: &shop}))

	g, err := repo.FindGlobalByEmail("staff@b.co")
	require.NoError(t, err)
	assert.Equal(t, "staff@b.co", g.Email)
	_, err = repo.FindGlobalByEmail("none@b.co")
	assert.Error(t, err)

	_, err = repo.FindByEmail("global@b.co", "")
	assert.NoError(t, err)
	_, err = repo.FindByEmail("staff@b.co", "")
	assert.Error(t, err, "no tenant means users without a restaurant only")

	users, total, err := repo.FindAll(1, 10, " STAFF ")
	require.NoError(t, err)
	assert.EqualValues(t, 1, total)
	require.Len(t, users, 1)
	assert.Equal(t, "staff@b.co", users[0].Email)

	users, total, _ = repo.FindAll(2, 1, "")
	assert.EqualValues(t, 2, total)
	assert.Len(t, users, 1)
}

func TestRepository_TokenLifecycle(t *testing.T) {
	repo, _ := isolatedRepo(t)
	u := &models.User{Email: "a@b.co", Password: "old"}
	require.NoError(t, repo.CreateUser(u))
	future, past := time.Now().Add(time.Hour), time.Now().Add(-time.Hour)

	t.Run("password reset token is single use and expires", func(t *testing.T) {
		require.NoError(t, repo.CreatePasswordResetToken(&models.PasswordResetToken{UserID: u.ID, Token: "p1", ExpiresAt: future}))
		require.NoError(t, repo.CreatePasswordResetToken(&models.PasswordResetToken{UserID: u.ID, Token: "p2", ExpiresAt: past}))
		got, err := repo.GetPasswordResetToken("p1")
		require.NoError(t, err)
		assert.Equal(t, u.ID, got.UserID)
		_, err = repo.GetPasswordResetToken("p2")
		assert.Error(t, err)
		require.NoError(t, repo.MarkPasswordResetTokenAsUsed("p1"))
		_, err = repo.GetPasswordResetToken("p1")
		assert.Error(t, err)
	})
	t.Run("update password", func(t *testing.T) {
		require.NoError(t, repo.UpdateUserPassword(u.ID, "new-hash"))
		got, _ := repo.FindUserByID(u.ID)
		assert.Equal(t, "new-hash", got.Password)
	})
	t.Run("email verification token", func(t *testing.T) {
		tok := &models.EmailVerificationToken{UserID: u.ID, Token: "e1", ExpiresAt: future}
		require.NoError(t, repo.CreateEmailVerificationToken(tok))
		got, err := repo.FindEmailVerificationToken("e1")
		require.NoError(t, err)
		require.NoError(t, repo.DeleteEmailVerificationToken(got.ID))
		_, err = repo.FindEmailVerificationToken("e1")
		assert.Error(t, err)
	})
	t.Run("revoke all refresh tokens", func(t *testing.T) {
		for _, k := range []string{"r1", "r2"} {
			require.NoError(t, repo.CreateRefreshToken(&models.RefreshToken{UserID: u.ID, Token: k, ExpiresAt: future}))
		}
		require.NoError(t, repo.RevokeAllRefreshTokensForUser(u.ID))
		for _, k := range []string{"r1", "r2"} {
			_, err := repo.GetRefreshToken(k)
			assert.Error(t, err, k)
		}
	})
}

func TestRepository_OAuthAccounts(t *testing.T) {
	repo, _ := isolatedRepo(t)
	u := &models.User{Email: "a@b.co", Password: "h"}
	require.NoError(t, repo.CreateUser(u))
	acc := &models.OAuthAccount{UserID: u.ID, Provider: "google", ProviderUserID: "sub-1", Email: "a@b.co"}
	require.NoError(t, repo.CreateOAuthAccount(acc))

	got, err := repo.FindOAuthAccount("google", "sub-1")
	require.NoError(t, err)
	assert.Equal(t, u.ID, got.UserID)
	_, err = repo.FindOAuthAccount("microsoft", "sub-1")
	assert.Error(t, err)

	dup := &models.OAuthAccount{UserID: u.ID, Provider: "google", ProviderUserID: "sub-1", Email: "a@b.co"}
	assert.Error(t, repo.CreateOAuthAccount(dup), "an external identity links to one account only")
}
