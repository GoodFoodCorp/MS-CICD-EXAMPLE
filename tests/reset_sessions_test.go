package tests

import (
	"auth-service/internal/models"
	"auth-service/internal/services"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
)

// Qui réinitialise son mot de passe veut chasser les sessions déjà ouvertes.
func TestResetPassword_ClosesExistingSessions(t *testing.T) {
	t.Setenv("JWT_SECRET", "test_secret")
	repo, _ := isolatedRepo(t)
	srv := services.NewAuthService(repo, new(MockEmailService))

	hash, err := bcrypt.GenerateFromPassword([]byte("OldPass123"), bcrypt.MinCost)
	require.NoError(t, err)
	user := &models.User{Email: "reset@t.com", Password: string(hash), IsEmailVerified: true}
	require.NoError(t, repo.CreateUser(user))
	_, refresh, err := srv.LoginUser(&models.LoginRequest{Email: "reset@t.com", Password: "OldPass123"})
	require.NoError(t, err)
	require.NoError(t, repo.CreatePasswordResetToken(&models.PasswordResetToken{
		UserID: user.ID, Token: "tok", ExpiresAt: time.Now().Add(time.Hour),
	}))

	require.NoError(t, srv.ResetPassword(&models.ResetPasswordRequest{
		Token: "tok", NewPassword: "NewPass123", ConfirmPassword: "NewPass123",
	}))

	_, _, err = srv.RefreshAccessToken(refresh)
	assert.ErrorContains(t, err, "session expirée")
}
