//go:build integration

package tests

import (
	"testing"

	"auth-service/internal/models"
	"auth-service/internal/services"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func newOAuthService(t *testing.T) (services.AuthService, *gorm.DB, func(email string) *models.User) {
	t.Helper()
	integrationEnv(t)
	repo, db := newMigratedRepo(t)
	svc := services.NewAuthService(repo, silentMailer{})
	find := func(email string) *models.User {
		u, err := repo.FindGlobalByEmail(email)
		require.NoError(t, err)
		return u
	}
	return svc, db, find
}

func TestIntegration_OAuth_NewIdentityCreatesVerifiedCustomer(t *testing.T) {
	svc, db, find := newOAuthService(t)

	access, refresh, err := svc.LoginWithOAuth(&models.OAuthProfile{Provider: "google", Subject: "sub-new", Email: " New@Example.test ", EmailVerified: true})
	require.NoError(t, err)
	assert.NotEmpty(t, access)
	assert.NotEmpty(t, refresh)

	u := find("new@example.test")
	assert.True(t, u.IsEmailVerified)
	var accounts, roles int64
	require.NoError(t, db.Model(&models.OAuthAccount{}).Where("user_id = ? AND provider = ?", u.ID, "google").Count(&accounts).Error)
	require.NoError(t, db.Table("user_roles").Where("user_id = ?", u.ID).Count(&roles).Error)
	assert.EqualValues(t, 1, accounts)
	assert.EqualValues(t, 1, roles, "gets the customer role")

	// Second login with the same identity reuses the account, no duplicate.
	_, _, err = svc.LoginWithOAuth(&models.OAuthProfile{Provider: "google", Subject: "sub-new", Email: "new@example.test", EmailVerified: true})
	require.NoError(t, err)
	var users int64
	require.NoError(t, db.Model(&models.User{}).Count(&users).Error)
	assert.EqualValues(t, 1, users)
}

func TestIntegration_OAuth_VerifiedEmailLinksExistingAccount(t *testing.T) {
	svc, db, find := newOAuthService(t)
	local := &models.RegisterRequest{Email: "existing@example.test", Password: fakePassword}
	id, err := svc.RegisterUser(local)
	require.NoError(t, err)

	_, _, err = svc.LoginWithOAuth(&models.OAuthProfile{Provider: "google", Subject: "sub-link", Email: "existing@example.test", EmailVerified: true})
	require.NoError(t, err)

	assert.Equal(t, id, find("existing@example.test").ID)
	var acc models.OAuthAccount
	require.NoError(t, db.Where("provider = ? AND provider_user_id = ?", "google", "sub-link").First(&acc).Error)
	assert.Equal(t, id, acc.UserID, "identity linked to the pre-existing account")
	var users int64
	require.NoError(t, db.Model(&models.User{}).Count(&users).Error)
	assert.EqualValues(t, 1, users)
}

// nOAuth: a provider that lets people claim any address without proving they
// own it must not be able to take over an existing local account.
func TestIntegration_OAuth_UnverifiedEmailCannotJoinExistingAccount(t *testing.T) {
	svc, db, _ := newOAuthService(t)
	_, err := svc.RegisterUser(&models.RegisterRequest{Email: "victim@example.test", Password: fakePassword})
	require.NoError(t, err)

	access, refresh, err := svc.LoginWithOAuth(&models.OAuthProfile{Provider: "laxprovider", Subject: "sub-attacker", Email: "victim@example.test", EmailVerified: false})
	require.Error(t, err)
	assert.Empty(t, access)
	assert.Empty(t, refresh)

	var accounts, users, tokens int64
	require.NoError(t, db.Model(&models.OAuthAccount{}).Count(&accounts).Error)
	require.NoError(t, db.Model(&models.User{}).Count(&users).Error)
	require.NoError(t, db.Model(&models.RefreshToken{}).Count(&tokens).Error)
	assert.Zero(t, accounts, "nothing linked")
	assert.EqualValues(t, 1, users, "no second account created either")
	assert.Zero(t, tokens, "no session issued")
}

func TestIntegration_OAuth_IncompleteProfileRefused(t *testing.T) {
	svc, db, _ := newOAuthService(t)
	for _, p := range []*models.OAuthProfile{nil, {Provider: "google", Email: "a@example.test"}, {Provider: "google", Subject: "s"}} {
		_, _, err := svc.LoginWithOAuth(p)
		assert.Error(t, err)
	}
	var users int64
	require.NoError(t, db.Model(&models.User{}).Count(&users).Error)
	assert.Zero(t, users)
}
