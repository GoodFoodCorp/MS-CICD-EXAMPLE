package tests

import (
	"auth-service/internal/models"
	"auth-service/internal/services"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"golang.org/x/crypto/bcrypt"
)

// ═══════════════════════════════════════════════════════
// AuthService Tests
// ═══════════════════════════════════════════════════════

func TestAuthService_PasswordResetFlow(t *testing.T) {
	os.Setenv("JWT_SECRET", "test_secret")
	repo := new(MockAuthRepository)
	email := new(MockEmailService)
	srv := services.NewAuthService(repo, email)

	t.Run("ForgotPassword", func(t *testing.T) {
		repo.On("FindGlobalByEmail", "f@t.com").Return(&models.User{ID: "U1", Email: "f@t.com"}, nil).Once()
		repo.On("CreatePasswordResetToken", mock.Anything).Return(nil).Once()
		email.On("SendPasswordResetEmail", mock.Anything, mock.Anything).Return(nil).Once()

		_, err := srv.ForgotPassword(&models.ForgotPasswordRequest{Email: "f@t.com"})
		assert.NoError(t, err)
		time.Sleep(50 * time.Millisecond)
	})

	t.Run("ResetPassword", func(t *testing.T) {
		oldHash, _ := bcrypt.GenerateFromPassword([]byte("OldPass123"), bcrypt.DefaultCost)
		req := &models.ResetPasswordRequest{Token: "tok", NewPassword: "NewPass123", ConfirmPassword: "NewPass123"}
		repo.On("GetPasswordResetToken", "tok").Return(&models.PasswordResetToken{UserID: "U1"}, nil).Once()
		repo.On("FindUserByID", "U1").Return(&models.User{Password: string(oldHash)}, nil).Once()
		repo.On("UpdateUserPassword", "U1", mock.Anything).Return(nil).Once()
		repo.On("RevokeAllRefreshTokensForUser", "U1").Return(nil).Once()
		repo.On("MarkPasswordResetTokenAsUsed", "tok").Return(nil).Once()
		assert.NoError(t, srv.ResetPassword(req))
		repo.AssertExpectations(t)
	})
}

// Un échec d'écriture ne doit jamais passer pour une réinitialisation réussie.
func TestAuthService_ResetPassword_WriteFailures(t *testing.T) {
	oldHash, _ := bcrypt.GenerateFromPassword([]byte("OldPass123"), bcrypt.MinCost)
	req := &models.ResetPasswordRequest{Token: "tok", NewPassword: "NewPass123", ConfirmPassword: "NewPass123"}

	for _, failing := range []string{"UpdateUserPassword", "RevokeAllRefreshTokensForUser", "MarkPasswordResetTokenAsUsed"} {
		t.Run(failing, func(t *testing.T) {
			repo := new(MockAuthRepository)
			srv := services.NewAuthService(repo, new(MockEmailService))
			result := func(method string) error {
				if method == failing {
					return errors.New("écriture impossible")
				}
				return nil
			}
			repo.On("GetPasswordResetToken", "tok").Return(&models.PasswordResetToken{UserID: "U1"}, nil)
			repo.On("FindUserByID", "U1").Return(&models.User{Password: string(oldHash)}, nil)
			repo.On("UpdateUserPassword", "U1", mock.Anything).Return(result("UpdateUserPassword"))
			repo.On("RevokeAllRefreshTokensForUser", "U1").Return(result("RevokeAllRefreshTokensForUser")).Maybe()
			repo.On("MarkPasswordResetTokenAsUsed", "tok").Return(result("MarkPasswordResetTokenAsUsed")).Maybe()

			assert.ErrorContains(t, srv.ResetPassword(req), "écriture impossible")
			if failing != "MarkPasswordResetTokenAsUsed" {
				// Le lien reste utilisable pour réessayer.
				repo.AssertNotCalled(t, "MarkPasswordResetTokenAsUsed", "tok")
			}
		})
	}
}

func TestAuthService_ChangePassword(t *testing.T) {
	os.Setenv("JWT_SECRET", "test_secret")

	t.Run("wrong current password", func(t *testing.T) {
		repo := new(MockAuthRepository)
		srv := services.NewAuthService(repo, new(MockEmailService))
		oldHash, _ := bcrypt.GenerateFromPassword([]byte("RealPass123"), bcrypt.DefaultCost)
		repo.On("FindUserByID", "U1").Return(&models.User{ID: "U1", Password: string(oldHash)}, nil).Once()

		err := srv.ChangePassword("U1", &models.ChangePasswordRequest{
			CurrentPassword: "WrongPass1", NewPassword: "NewPass123", ConfirmPassword: "NewPass123",
		})
		assert.ErrorContains(t, err, "mot de passe actuel incorrect")
	})

	t.Run("success revokes existing sessions", func(t *testing.T) {
		repo := new(MockAuthRepository)
		srv := services.NewAuthService(repo, new(MockEmailService))
		oldHash, _ := bcrypt.GenerateFromPassword([]byte("RealPass123"), bcrypt.DefaultCost)
		repo.On("FindUserByID", "U1").Return(&models.User{ID: "U1", Password: string(oldHash)}, nil).Once()
		repo.On("UpdateUserPassword", "U1", mock.Anything).Return(nil).Once()
		repo.On("RevokeAllRefreshTokensForUser", "U1").Return(nil).Once()

		err := srv.ChangePassword("U1", &models.ChangePasswordRequest{
			CurrentPassword: "RealPass123", NewPassword: "NewPass456", ConfirmPassword: "NewPass456",
		})
		assert.NoError(t, err)
		repo.AssertExpectations(t)
	})
}

func TestAuthService_DeleteAccount(t *testing.T) {
	os.Setenv("JWT_SECRET", "test_secret")

	t.Run("wrong password", func(t *testing.T) {
		repo := new(MockAuthRepository)
		srv := services.NewAuthService(repo, new(MockEmailService))
		hash, _ := bcrypt.GenerateFromPassword([]byte("RealPass123"), bcrypt.DefaultCost)
		repo.On("FindUserByID", "U1").Return(&models.User{ID: "U1", Password: string(hash)}, nil).Once()

		err := srv.DeleteAccount("U1", &models.DeleteAccountRequest{Password: "WrongPass"})
		assert.ErrorContains(t, err, "mot de passe incorrect")
	})

	t.Run("success revokes sessions then deletes", func(t *testing.T) {
		repo := new(MockAuthRepository)
		srv := services.NewAuthService(repo, new(MockEmailService))
		hash, _ := bcrypt.GenerateFromPassword([]byte("RealPass123"), bcrypt.DefaultCost)
		repo.On("FindUserByID", "U1").Return(&models.User{ID: "U1", Password: string(hash)}, nil).Once()
		repo.On("RevokeAllRefreshTokensForUser", "U1").Return(nil).Once()
		repo.On("DeleteUser", "U1").Return(nil).Once()

		err := srv.DeleteAccount("U1", &models.DeleteAccountRequest{Password: "RealPass123"})
		assert.NoError(t, err)
		repo.AssertExpectations(t)
	})
}

func TestAuthService_VerifyEmail(t *testing.T) {
	os.Setenv("JWT_SECRET", "test_secret")
	repo := new(MockAuthRepository)
	email := new(MockEmailService)
	srv := services.NewAuthService(repo, email)

	vt := &models.EmailVerificationToken{UserID: "U1", ID: 1}
	repo.On("FindEmailVerificationToken", "tok").Return(vt, nil).Once()
	repo.On("MarkUserAsVerified", "U1").Return(nil).Once()
	repo.On("DeleteEmailVerificationToken", uint(1)).Return(nil).Once()

	err := srv.VerifyEmail("tok")
	assert.NoError(t, err)
}

// ═══════════════════════════════════════════════════════
// UserAdminService Tests
// ═══════════════════════════════════════════════════════

func TestUserAdminService_GetAllUsers(t *testing.T) {
	repo := new(MockAuthRepository)
	srv := services.NewUserAdminService(repo)

	repo.On("FindAll", 1, 10, "jean").Return([]models.User{{ID: "U1"}}, int64(1), nil).Once()
	users, total, err := srv.GetAllUsers(1, 10, "jean")
	assert.NoError(t, err)
	assert.Equal(t, int64(1), total)
	assert.Len(t, users, 1)
}

func TestUserAdminService_GetAllUsers_CapsThePageSize(t *testing.T) {
	repo := new(MockAuthRepository)
	srv := services.NewUserAdminService(repo)

	repo.On("FindAll", 1, 100, "").Return([]models.User{}, int64(0), nil).Once()
	_, _, err := srv.GetAllUsers(0, 100000, "")
	assert.NoError(t, err)
	repo.AssertExpectations(t)
}

func TestUserAdminService_SetUserAccess(t *testing.T) {
	restaurant := "11111111-1111-1111-1111-111111111111"

	t.Run("a manager is attached to their restaurant", func(t *testing.T) {
		repo := new(MockAuthRepository)
		srv := services.NewUserAdminService(repo)
		repo.On("FindUserByID", "U1").Return(&models.User{ID: "U1"}, nil)
		repo.On("FindRoleBySlug", "manager").Return(&models.Role{ID: 2, Slug: "manager"}, nil)
		repo.On("SetUserAccess", "U1", uint(2), &restaurant).Return(nil).Once()

		user, err := srv.SetUserAccess("ADMIN", "U1", "manager", restaurant)

		assert.NoError(t, err)
		assert.Equal(t, restaurant, *user.TenantID)
		assert.Equal(t, "manager", user.Roles[0].Slug)
		repo.AssertExpectations(t)
	})

	t.Run("other roles belong to no restaurant", func(t *testing.T) {
		repo := new(MockAuthRepository)
		srv := services.NewUserAdminService(repo)
		repo.On("FindUserByID", "U1").Return(&models.User{ID: "U1", TenantID: &restaurant}, nil)
		repo.On("FindRoleBySlug", "livreur").Return(&models.Role{ID: 5, Slug: "livreur"}, nil)
		repo.On("SetUserAccess", "U1", uint(5), (*string)(nil)).Return(nil).Once()

		user, err := srv.SetUserAccess("ADMIN", "U1", "livreur", restaurant)

		assert.NoError(t, err)
		assert.Nil(t, user.TenantID)
	})

	t.Run("refusals", func(t *testing.T) {
		repo := new(MockAuthRepository)
		srv := services.NewUserAdminService(repo)
		repo.On("FindUserByID", "GHOST").Return(nil, assert.AnError)

		_, err := srv.SetUserAccess("ADMIN", "U1", "superuser", "")
		assert.ErrorIs(t, err, services.ErrUnknownRole)
		_, err = srv.SetUserAccess("ADMIN", "U1", "manager", "not-a-restaurant")
		assert.ErrorIs(t, err, services.ErrManagerNeedsShop)
		_, err = srv.SetUserAccess("ADMIN", "ADMIN", "user", "")
		assert.ErrorIs(t, err, services.ErrSelfDemotion)
		_, err = srv.SetUserAccess("ADMIN", "GHOST", "user", "")
		assert.ErrorIs(t, err, services.ErrUserNotFound)
		repo.AssertNotCalled(t, "SetUserAccess", mock.Anything, mock.Anything, mock.Anything)
	})
}

func TestUserAdminService_GetUserByID(t *testing.T) {
	repo := new(MockAuthRepository)
	srv := services.NewUserAdminService(repo)

	repo.On("FindUserByID", "U1").Return(&models.User{ID: "U1"}, nil).Once()
	u, err := srv.GetUserByID("U1")
	assert.NoError(t, err)
	assert.Equal(t, "U1", u.ID)
}

func TestUserAdminService_GetUserByEmail(t *testing.T) {
	repo := new(MockAuthRepository)
	srv := services.NewUserAdminService(repo)

	repo.On("FindGlobalByEmail", "e@e.com").Return(&models.User{Email: "e@e.com"}, nil).Once()
	u, err := srv.GetUserByEmail("e@e.com")
	assert.NoError(t, err)
	assert.Equal(t, "e@e.com", u.Email)
}

func TestRoleService_CreateRole(t *testing.T) {
	repo := new(MockAuthRepository)
	srv := services.NewRoleService(repo)

	t.Run("Success", func(t *testing.T) {
		repo.On("FindRoleByName", "editor").Return(nil, errors.New("not found")).Once()
		repo.On("CreateRole", mock.Anything).Return(nil).Once()
		assert.NoError(t, srv.CreateRole("editor", "Can edit"))
	})

	t.Run("AlreadyExists", func(t *testing.T) {
		repo.On("FindRoleByName", "admin").Return(&models.Role{}, nil).Once()
		err := srv.CreateRole("admin", "Boss")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "existe déjà")
	})
}

func TestRoleService_RemoveRoleFromUser(t *testing.T) {
	repo := new(MockAuthRepository)
	srv := services.NewRoleService(repo)

	repo.On("RemoveRoleFromUser", "U1", uint(2)).Return(nil).Once()
	assert.NoError(t, srv.RemoveRoleFromUser("U1", 2))
}

func TestRoleService_GetUserRoles(t *testing.T) {
	repo := new(MockAuthRepository)
	srv := services.NewRoleService(repo)

	repo.On("GetUserRoles", "U1").Return([]models.Role{{ID: 1, Name: "admin"}}, nil).Once()
	roles, err := srv.GetUserRoles("U1")
	assert.NoError(t, err)
	assert.Len(t, roles, 1)
}
