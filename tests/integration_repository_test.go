//go:build integration

package tests

import (
	"testing"
	"time"

	"auth-service/internal/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestIntegration_Migrations_FreshSchemaAndIdempotent(t *testing.T) {
	db, schema := newSchemaDB(t)

	require.NoError(t, db.AutoMigrate(authModels()...))
	require.NoError(t, db.AutoMigrate(authModels()...), "migrating twice must be a no-op")

	for _, table := range []string{"users", "roles", "user_roles", "refresh_tokens", "password_reset_tokens", "email_verification_tokens", "o_auth_accounts"} {
		var n int64
		require.NoError(t, db.Raw("SELECT count(*) FROM information_schema.tables WHERE table_schema = ? AND table_name = ?", schema, table).Scan(&n).Error)
		assert.EqualValues(t, 1, n, "table %s should exist in schema %s", table, schema)
	}
	var public int64
	require.NoError(t, db.Raw("SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public' AND table_name = 'users'").Scan(&public).Error)
	assert.Zero(t, public, "tests must not touch the public schema")

	// The unique indexes the application relies on are really there.
	for _, idx := range []string{"idx_users_email", "idx_refresh_tokens_token", "idx_provider_subject"} {
		var n int64
		require.NoError(t, db.Raw("SELECT count(*) FROM pg_indexes WHERE schemaname = ? AND indexname = ? AND indexdef LIKE 'CREATE UNIQUE%'", schema, idx).Scan(&n).Error)
		assert.EqualValues(t, 1, n, "unique index %s", idx)
	}
}

func TestIntegration_Users_CreateFindAndUniqueEmail(t *testing.T) {
	repo, db := newMigratedRepo(t)

	u := mustUser(t, repo, "alice@example.test")
	assert.NotEmpty(t, u.ID, "BeforeCreate assigns a uuid")
	assert.False(t, u.IsEmailVerified, "new accounts start unverified")

	byID, err := repo.FindUserByID(u.ID)
	require.NoError(t, err)
	assert.Equal(t, "alice@example.test", byID.Email)

	global, err := repo.FindGlobalByEmail("alice@example.test")
	require.NoError(t, err)
	assert.Equal(t, u.ID, global.ID)

	_, err = repo.FindGlobalByEmail("nobody@example.test")
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)

	dup := &models.User{Email: "alice@example.test", Password: "fake"}
	assert.ErrorIs(t, repo.CreateUser(dup), gorm.ErrDuplicatedKey, "the unique index refuses a second account with the same email")

	var n int64
	require.NoError(t, db.Model(&models.User{}).Count(&n).Error)
	assert.EqualValues(t, 1, n)
}

func TestIntegration_Users_FindByEmailIsTenantScoped(t *testing.T) {
	repo, db := newMigratedRepo(t)
	tenant := "00000000-0000-4000-8000-000000000001"
	staff := mustUser(t, repo, "staff@example.test")
	require.NoError(t, db.Model(staff).Update("tenant_id", tenant).Error)
	plain := mustUser(t, repo, "customer@example.test")

	got, err := repo.FindByEmail("staff@example.test", tenant)
	require.NoError(t, err)
	assert.Equal(t, staff.ID, got.ID)

	_, err = repo.FindByEmail("staff@example.test", "")
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound, "a tenant account is not a global one")

	got, err = repo.FindByEmail("customer@example.test", "")
	require.NoError(t, err)
	assert.Equal(t, plain.ID, got.ID)
}

func TestIntegration_Users_FindAllPagingAndSearch(t *testing.T) {
	repo, _ := newMigratedRepo(t)
	for _, e := range []string{"a@example.test", "b@example.test", "c@other.test"} {
		mustUser(t, repo, e)
		time.Sleep(5 * time.Millisecond) // distinct created_at for the ordering check
	}

	all, total, err := repo.FindAll(1, 2, "")
	require.NoError(t, err)
	assert.EqualValues(t, 3, total)
	require.Len(t, all, 2)
	assert.Equal(t, "c@other.test", all[0].Email, "newest first")

	page2, _, err := repo.FindAll(2, 2, "")
	require.NoError(t, err)
	assert.Len(t, page2, 1)

	found, total, err := repo.FindAll(1, 10, "  EXAMPLE ")
	require.NoError(t, err)
	assert.EqualValues(t, 2, total)
	assert.Len(t, found, 2, "search is a trimmed, case-insensitive substring")
}

func TestIntegration_EmailVerificationToken(t *testing.T) {
	repo, _ := newMigratedRepo(t)
	u := mustUser(t, repo, "verify@example.test")

	require.NoError(t, repo.CreateEmailVerificationToken(&models.EmailVerificationToken{UserID: u.ID, Token: "fake-verify-ok", ExpiresAt: time.Now().Add(time.Hour)}))
	require.NoError(t, repo.CreateEmailVerificationToken(&models.EmailVerificationToken{UserID: u.ID, Token: "fake-verify-old", ExpiresAt: time.Now().Add(-time.Minute)}))
	assert.Error(t, repo.CreateEmailVerificationToken(&models.EmailVerificationToken{UserID: u.ID, Token: "fake-verify-ok", ExpiresAt: time.Now().Add(time.Hour)}), "token values are unique")

	_, err := repo.FindEmailVerificationToken("fake-verify-old")
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound, "an expired token is not found")

	evt, err := repo.FindEmailVerificationToken("fake-verify-ok")
	require.NoError(t, err)
	require.NoError(t, repo.MarkUserAsVerified(evt.UserID))
	require.NoError(t, repo.DeleteEmailVerificationToken(evt.ID))

	_, err = repo.FindEmailVerificationToken("fake-verify-ok")
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound, "a token is single use")
	got, err := repo.FindUserByID(u.ID)
	require.NoError(t, err)
	assert.True(t, got.IsEmailVerified)
}

func TestIntegration_PasswordResetToken(t *testing.T) {
	repo, _ := newMigratedRepo(t)
	u := mustUser(t, repo, "reset@example.test")

	require.NoError(t, repo.CreatePasswordResetToken(&models.PasswordResetToken{UserID: u.ID, Token: "fake-reset-ok", ExpiresAt: time.Now().Add(15 * time.Minute)}))
	require.NoError(t, repo.CreatePasswordResetToken(&models.PasswordResetToken{UserID: u.ID, Token: "fake-reset-old", ExpiresAt: time.Now().Add(-time.Second)}))

	_, err := repo.GetPasswordResetToken("fake-reset-old")
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound, "expired")

	prt, err := repo.GetPasswordResetToken("fake-reset-ok")
	require.NoError(t, err)
	assert.Equal(t, u.ID, prt.UserID)

	require.NoError(t, repo.UpdateUserPassword(u.ID, "fake-new-hash"))
	require.NoError(t, repo.MarkPasswordResetTokenAsUsed("fake-reset-ok"))

	_, err = repo.GetPasswordResetToken("fake-reset-ok")
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound, "a used token cannot be replayed")
	got, err := repo.FindUserByID(u.ID)
	require.NoError(t, err)
	assert.Equal(t, "fake-new-hash", got.Password)
}

func TestIntegration_RefreshTokens_RevocationAndExpiry(t *testing.T) {
	repo, db := newMigratedRepo(t)
	u := mustUser(t, repo, "session@example.test")
	other := mustUser(t, repo, "other@example.test")
	exp := time.Now().Add(time.Hour)
	for _, rt := range []models.RefreshToken{
		{UserID: u.ID, Token: "h1", ExpiresAt: exp},
		{UserID: u.ID, Token: "h2", ExpiresAt: exp},
		{UserID: u.ID, Token: "h-expired", ExpiresAt: time.Now().Add(-time.Hour)},
		{UserID: other.ID, Token: "h-other", ExpiresAt: exp},
	} {
		require.NoError(t, repo.CreateRefreshToken(&rt))
	}
	assert.Error(t, repo.CreateRefreshToken(&models.RefreshToken{UserID: u.ID, Token: "h1", ExpiresAt: exp}), "hash is unique")

	got, err := repo.GetRefreshToken("h1")
	require.NoError(t, err)
	assert.Equal(t, u.ID, got.UserID)
	_, err = repo.GetRefreshToken("h-expired")
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)

	require.NoError(t, repo.RevokeRefreshToken("h1"))
	_, err = repo.GetRefreshToken("h1")
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound, "a revoked token is not usable")
	_, err = repo.GetRefreshToken("h2")
	assert.NoError(t, err, "other sessions of the user are untouched")

	require.NoError(t, repo.RevokeAllRefreshTokensForUser(u.ID))
	_, err = repo.GetRefreshToken("h2")
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = repo.GetRefreshToken("h-other")
	assert.NoError(t, err, "another user's session survives")

	var revoked int64
	require.NoError(t, db.Model(&models.RefreshToken{}).Where("revoked = ?", true).Count(&revoked).Error)
	assert.EqualValues(t, 3, revoked, "h1, h2 and the already-expired h-expired are flagged")
}

func TestIntegration_Roles_AssignRemoveAndSetAccess(t *testing.T) {
	repo, _ := newMigratedRepo(t)
	u := mustUser(t, repo, "roles@example.test")
	userRole, err := repo.FindRoleBySlug("user")
	require.NoError(t, err)
	manager, err := repo.FindRoleByName("manager")
	require.NoError(t, err)
	assert.Equal(t, "manager", manager.Slug, "slug generated from the name")
	assert.Error(t, repo.CreateRole(&models.Role{Name: "user"}), "role names are unique")

	require.NoError(t, repo.AssignRoleToUser(u.ID, userRole.ID))
	roles, err := repo.GetUserRoles(u.ID)
	require.NoError(t, err)
	require.Len(t, roles, 1)
	assert.Equal(t, userRole.ID, roles[0].ID)

	byID, err := repo.FindRoleByID(manager.ID)
	require.NoError(t, err)
	assert.Equal(t, "manager", byID.Name)
	all, err := repo.GetAllRoles()
	require.NoError(t, err)
	assert.Len(t, all, 4)

	// Role change = single role + tenant + every session revoked.
	require.NoError(t, repo.CreateRefreshToken(&models.RefreshToken{UserID: u.ID, Token: "live", ExpiresAt: time.Now().Add(time.Hour)}))
	tenant := "00000000-0000-4000-8000-0000000000aa"
	require.NoError(t, repo.SetUserAccess(u.ID, manager.ID, &tenant))

	roles, err = repo.GetUserRoles(u.ID)
	require.NoError(t, err)
	require.Len(t, roles, 1)
	assert.Equal(t, "manager", roles[0].Slug)
	got, err := repo.FindUserByID(u.ID)
	require.NoError(t, err)
	require.NotNil(t, got.TenantID)
	assert.Equal(t, tenant, *got.TenantID)
	_, err = repo.GetRefreshToken("live")
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound, "SetUserAccess logs the user out everywhere")

	require.NoError(t, repo.SetUserAccess(u.ID, userRole.ID, nil))
	got, err = repo.FindUserByID(u.ID)
	require.NoError(t, err)
	assert.Nil(t, got.TenantID, "a non-manager has no restaurant")

	require.NoError(t, repo.RemoveRoleFromUser(u.ID, userRole.ID))
	roles, err = repo.GetUserRoles(u.ID)
	require.NoError(t, err)
	assert.Empty(t, roles)
}

func TestIntegration_OAuthAccounts_UniquePerProviderSubject(t *testing.T) {
	repo, _ := newMigratedRepo(t)
	a := mustUser(t, repo, "oauth-a@example.test")
	b := mustUser(t, repo, "oauth-b@example.test")

	require.NoError(t, repo.CreateOAuthAccount(&models.OAuthAccount{UserID: a.ID, Provider: "google", ProviderUserID: "sub-1", Email: a.Email}))
	require.NoError(t, repo.CreateOAuthAccount(&models.OAuthAccount{UserID: a.ID, Provider: "microsoft", ProviderUserID: "sub-1", Email: a.Email}), "same subject at another provider is fine")

	acc, err := repo.FindOAuthAccount("google", "sub-1")
	require.NoError(t, err)
	assert.Equal(t, a.ID, acc.UserID)
	_, err = repo.FindOAuthAccount("google", "missing")
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)

	err = repo.CreateOAuthAccount(&models.OAuthAccount{UserID: b.ID, Provider: "google", ProviderUserID: "sub-1", Email: b.Email})
	assert.ErrorIs(t, err, gorm.ErrDuplicatedKey, "one external identity cannot belong to two users")
}

func TestIntegration_DeleteUser_ErasesEverything(t *testing.T) {
	repo, db := newMigratedRepo(t)
	u := mustUser(t, repo, "erase@example.test")
	keep := mustUser(t, repo, "keep@example.test")
	role, _ := repo.FindRoleBySlug("user")
	exp := time.Now().Add(time.Hour)
	for _, id := range []string{u.ID, keep.ID} {
		require.NoError(t, repo.AssignRoleToUser(id, role.ID))
		require.NoError(t, repo.CreateRefreshToken(&models.RefreshToken{UserID: id, Token: "rt-" + id, ExpiresAt: exp}))
		require.NoError(t, repo.CreateEmailVerificationToken(&models.EmailVerificationToken{UserID: id, Token: "ev-" + id, ExpiresAt: exp}))
		require.NoError(t, repo.CreatePasswordResetToken(&models.PasswordResetToken{UserID: id, Token: "pr-" + id, ExpiresAt: exp}))
		require.NoError(t, repo.CreateOAuthAccount(&models.OAuthAccount{UserID: id, Provider: "google", ProviderUserID: "s-" + id, Email: "x@example.test"}))
	}

	require.NoError(t, repo.DeleteUser(u.ID))

	for _, m := range []any{&models.User{}, &models.UserRole{}, &models.RefreshToken{}, &models.EmailVerificationToken{}, &models.PasswordResetToken{}, &models.OAuthAccount{}} {
		var gone, kept int64
		col := "user_id"
		if _, ok := m.(*models.User); ok {
			col = "id"
		}
		require.NoError(t, db.Unscoped().Model(m).Where(col+" = ?", u.ID).Count(&gone).Error)
		require.NoError(t, db.Unscoped().Model(m).Where(col+" = ?", keep.ID).Count(&kept).Error)
		assert.Zero(t, gone, "%T rows of the erased user", m)
		assert.EqualValues(t, 1, kept, "%T rows of the other user", m)
	}

	// The address is free again.
	mustUser(t, repo, "erase@example.test")
}

func TestIntegration_PurgeDeletedUsers(t *testing.T) {
	repo, db := newMigratedRepo(t)
	soft := mustUser(t, repo, "soft@example.test")
	mustUser(t, repo, "alive@example.test")
	require.NoError(t, repo.CreateRefreshToken(&models.RefreshToken{UserID: soft.ID, Token: "soft-rt", ExpiresAt: time.Now().Add(time.Hour)}))
	require.NoError(t, db.Delete(soft).Error) // legacy soft delete

	purged, err := repo.PurgeDeletedUsers()
	require.NoError(t, err)
	assert.EqualValues(t, 1, purged)
	var n int64
	require.NoError(t, db.Unscoped().Model(&models.User{}).Count(&n).Error)
	assert.EqualValues(t, 1, n)
	require.NoError(t, db.Model(&models.RefreshToken{}).Count(&n).Error)
	assert.Zero(t, n)

	purged, err = repo.PurgeDeletedUsers()
	require.NoError(t, err)
	assert.Zero(t, purged, "idempotent")
}
