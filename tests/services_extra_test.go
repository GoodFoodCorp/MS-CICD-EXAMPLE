package tests

import (
	"auth-service/internal/models"
	"auth-service/internal/services"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"golang.org/x/crypto/bcrypt"
)

func hashed(t *testing.T, pw string) string {
	t.Helper()
	h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.MinCost)
	assert.NoError(t, err)
	return string(h)
}

// userService absorbs the fire-and-forget calls to user-service.
func userService(t *testing.T) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	t.Cleanup(srv.Close)
	t.Setenv("USER_SERVICE_URL", srv.URL)
	t.Setenv("JWT_SECRET", "test_secret")
}

func newAuth(t *testing.T) (services.AuthService, *MockAuthRepository, *MockEmailService) {
	userService(t)
	repo, email := new(MockAuthRepository), new(MockEmailService)
	return services.NewAuthService(repo, email), repo, email
}

func TestRegisterUser(t *testing.T) {
	t.Run("weak password is refused before any lookup", func(t *testing.T) {
		srv, repo, _ := newAuth(t)
		_, err := srv.RegisterUser(&models.RegisterRequest{Email: "a@b.co", Password: "short"})
		var in services.InputError
		assert.ErrorAs(t, err, &in)
		repo.AssertNotCalled(t, "FindGlobalByEmail", mock.Anything)
	})
	t.Run("email already taken", func(t *testing.T) {
		srv, repo, _ := newAuth(t)
		repo.On("FindGlobalByEmail", "a@b.co").Return(&models.User{ID: "U"}, nil)
		_, err := srv.RegisterUser(&models.RegisterRequest{Email: " A@B.co ", Password: "Abcdef12"})
		assert.ErrorIs(t, err, services.ErrEmailTaken)
	})
	t.Run("create error", func(t *testing.T) {
		srv, repo, _ := newAuth(t)
		repo.On("FindGlobalByEmail", "a@b.co").Return(nil, errors.New("none"))
		repo.On("CreateUser", mock.Anything).Return(errors.New("db"))
		_, err := srv.RegisterUser(&models.RegisterRequest{Email: "a@b.co", Password: "Abcdef12"})
		assert.EqualError(t, err, "db")
	})
	t.Run("auto verified account needs no email", func(t *testing.T) {
		t.Setenv("AUTO_VERIFY_EMAIL", "true")
		srv, repo, email := newAuth(t)
		repo.On("FindGlobalByEmail", "a@b.co").Return(nil, errors.New("none"))
		repo.On("CreateUser", mock.MatchedBy(func(u *models.User) bool {
			return u.IsEmailVerified && u.Password != "Abcdef12" && u.TenantID == nil
		})).Return(nil)
		repo.On("FindRoleBySlug", "user").Return(&models.Role{ID: 3}, nil)
		repo.On("AssignRoleToUser", mock.Anything, uint(3)).Return(nil)
		_, err := srv.RegisterUser(&models.RegisterRequest{Email: "a@b.co", Password: "Abcdef12"})
		assert.NoError(t, err)
		email.AssertNotCalled(t, "SendVerificationEmail", mock.Anything, mock.Anything)
	})
	t.Run("unverified account gets a token and an email", func(t *testing.T) {
		t.Setenv("AUTO_VERIFY_EMAIL", "false")
		srv, repo, email := newAuth(t)
		repo.On("FindGlobalByEmail", "a@b.co").Return(nil, errors.New("none"))
		repo.On("CreateUser", mock.Anything).Return(nil)
		repo.On("FindRoleBySlug", "user").Return(nil, errors.New("missing"))
		repo.On("CreateEmailVerificationToken", mock.Anything).Return(nil)
		sent := make(chan struct{})
		email.On("SendVerificationEmail", "a@b.co", mock.Anything).Return(errors.New("smtp")).Run(func(mock.Arguments) { close(sent) })
		_, err := srv.RegisterUser(&models.RegisterRequest{Email: "a@b.co", Password: "Abcdef12"})
		assert.NoError(t, err)
		select {
		case <-sent:
		case <-time.After(2 * time.Second):
			t.Fatal("verification email never sent")
		}
	})
}

func TestLoginUser(t *testing.T) {
	user := func(verified bool) *models.User {
		return &models.User{ID: "U1", Email: "a@b.co", Password: hashed(t, "Abcdef12"), IsEmailVerified: verified}
	}
	t.Run("unknown email", func(t *testing.T) {
		srv, repo, _ := newAuth(t)
		repo.On("FindGlobalByEmail", "a@b.co").Return(nil, errors.New("none"))
		_, _, err := srv.LoginUser(&models.LoginRequest{Email: "A@b.co", Password: "x"})
		assert.EqualError(t, err, "identifiants incorrects")
	})
	t.Run("wrong password", func(t *testing.T) {
		srv, repo, _ := newAuth(t)
		repo.On("FindGlobalByEmail", "a@b.co").Return(user(true), nil)
		_, _, err := srv.LoginUser(&models.LoginRequest{Email: "a@b.co", Password: "Wrong1234"})
		assert.EqualError(t, err, "identifiants incorrects")
	})
	t.Run("unverified email", func(t *testing.T) {
		srv, repo, _ := newAuth(t)
		repo.On("FindGlobalByEmail", "a@b.co").Return(user(false), nil)
		_, _, err := srv.LoginUser(&models.LoginRequest{Email: "a@b.co", Password: "Abcdef12"})
		assert.ErrorContains(t, err, "vérifier votre email")
	})
	t.Run("success issues a pair stored hashed", func(t *testing.T) {
		srv, repo, _ := newAuth(t)
		repo.On("FindGlobalByEmail", "a@b.co").Return(user(true), nil)
		repo.On("GetUserRoles", "U1").Return([]models.Role{{Name: "Client", Slug: "user"}}, nil)
		var stored *models.RefreshToken
		repo.On("CreateRefreshToken", mock.Anything).Run(func(a mock.Arguments) { stored = a.Get(0).(*models.RefreshToken) }).Return(nil)
		access, refresh, err := srv.LoginUser(&models.LoginRequest{Email: "a@b.co", Password: "Abcdef12"})
		assert.NoError(t, err)
		assert.NotEmpty(t, access)
		assert.NotEqual(t, refresh, stored.Token, "only the hash of the refresh token is stored")
		assert.Equal(t, "U1", stored.UserID)
	})
	t.Run("missing signing secret", func(t *testing.T) {
		srv, repo, _ := newAuth(t)
		t.Setenv("JWT_SECRET", "")
		repo.On("FindGlobalByEmail", "a@b.co").Return(user(true), nil)
		_, _, err := srv.LoginUser(&models.LoginRequest{Email: "a@b.co", Password: "Abcdef12"})
		assert.ErrorContains(t, err, "JWT_SECRET")
	})
	t.Run("refresh token storage failure", func(t *testing.T) {
		srv, repo, _ := newAuth(t)
		repo.On("FindGlobalByEmail", "a@b.co").Return(user(true), nil)
		repo.On("GetUserRoles", "U1").Return([]models.Role{}, nil)
		repo.On("CreateRefreshToken", mock.Anything).Return(errors.New("db"))
		_, _, err := srv.LoginUser(&models.LoginRequest{Email: "a@b.co", Password: "Abcdef12"})
		assert.EqualError(t, err, "db")
	})
}

func TestAuthService_MiscBranches(t *testing.T) {
	t.Run("verify email errors", func(t *testing.T) {
		srv, repo, _ := newAuth(t)
		repo.On("FindEmailVerificationToken", "bad").Return(nil, errors.New("none"))
		assert.EqualError(t, srv.VerifyEmail("bad"), "token invalide ou expiré")

		repo.On("FindEmailVerificationToken", "ok").Return(&models.EmailVerificationToken{ID: 4, UserID: "U"}, nil)
		repo.On("MarkUserAsVerified", "U").Return(errors.New("db")).Once()
		assert.EqualError(t, srv.VerifyEmail("ok"), "db")
	})
	t.Run("forgot password never reveals unknown accounts", func(t *testing.T) {
		srv, repo, email := newAuth(t)
		repo.On("FindGlobalByEmail", "x@y.zz").Return(nil, errors.New("none"))
		_, err := srv.ForgotPassword(&models.ForgotPasswordRequest{Email: "x@y.zz"})
		assert.NoError(t, err)
		email.AssertNotCalled(t, "SendPasswordResetEmail", mock.Anything, mock.Anything)
	})
	t.Run("reset password refusals", func(t *testing.T) {
		srv, repo, _ := newAuth(t)
		assert.ErrorContains(t, srv.ResetPassword(&models.ResetPasswordRequest{NewPassword: "Abcdef12", ConfirmPassword: "Abcdef13"}), "ne correspondent pas")
		assert.Error(t, srv.ResetPassword(&models.ResetPasswordRequest{NewPassword: "weak", ConfirmPassword: "weak"}))

		req := &models.ResetPasswordRequest{Token: "t", NewPassword: "Abcdef12", ConfirmPassword: "Abcdef12"}
		repo.On("GetPasswordResetToken", "t").Return(nil, errors.New("none")).Once()
		assert.EqualError(t, srv.ResetPassword(req), "token invalide")

		repo.On("GetPasswordResetToken", "t").Return(&models.PasswordResetToken{UserID: "U"}, nil)
		repo.On("FindUserByID", "U").Return(nil, errors.New("none")).Once()
		assert.EqualError(t, srv.ResetPassword(req), "utilisateur introuvable")

		repo.On("FindUserByID", "U").Return(&models.User{Password: hashed(t, "Abcdef12")}, nil).Once()
		assert.ErrorContains(t, srv.ResetPassword(req), "réutiliser")
		repo.AssertNotCalled(t, "UpdateUserPassword", mock.Anything, mock.Anything)
	})
	t.Run("upgrade to delivery", func(t *testing.T) {
		srv, repo, _ := newAuth(t)
		repo.On("FindRoleBySlug", "livreur").Return(&models.Role{ID: 9}, nil).Once()
		repo.On("AssignRoleToUser", "U", uint(9)).Return(nil).Once()
		assert.NoError(t, srv.UpgradeToDelivery("U"))
		repo.On("FindRoleBySlug", "livreur").Return(nil, errors.New("none")).Once()
		assert.EqualError(t, srv.UpgradeToDelivery("U"), "rôle livreur introuvable")
	})
	t.Run("change password refusals", func(t *testing.T) {
		srv, repo, _ := newAuth(t)
		u := &models.User{ID: "U", Password: hashed(t, "Abcdef12")}
		assert.ErrorContains(t, srv.ChangePassword("U", &models.ChangePasswordRequest{NewPassword: "Abcdef12", ConfirmPassword: "x"}), "ne correspondent pas")
		assert.Error(t, srv.ChangePassword("U", &models.ChangePasswordRequest{NewPassword: "weak", ConfirmPassword: "weak"}))

		ok := &models.ChangePasswordRequest{CurrentPassword: "Abcdef12", NewPassword: "Zyxwvu98", ConfirmPassword: "Zyxwvu98"}
		repo.On("FindUserByID", "U").Return(nil, errors.New("none")).Once()
		assert.EqualError(t, srv.ChangePassword("U", ok), "utilisateur introuvable")

		repo.On("FindUserByID", "U").Return(u, nil)
		same := &models.ChangePasswordRequest{CurrentPassword: "Abcdef12", NewPassword: "Abcdef12", ConfirmPassword: "Abcdef12"}
		assert.ErrorContains(t, srv.ChangePassword("U", same), "réutiliser")

		repo.On("UpdateUserPassword", "U", mock.Anything).Return(errors.New("db")).Once()
		assert.EqualError(t, srv.ChangePassword("U", ok), "db")
		repo.AssertNotCalled(t, "RevokeAllRefreshTokensForUser", "U")
	})
	t.Run("delete account refusals and success", func(t *testing.T) {
		srv, repo, _ := newAuth(t)
		req := &models.DeleteAccountRequest{Password: "Abcdef12"}
		repo.On("FindUserByID", "gone").Return(nil, errors.New("none")).Once()
		assert.EqualError(t, srv.DeleteAccount("gone", req), "utilisateur introuvable")

		repo.On("FindUserByID", "U").Return(&models.User{Password: hashed(t, "Abcdef12")}, nil)
		assert.EqualError(t, srv.DeleteAccount("U", &models.DeleteAccountRequest{Password: "bad"}), "mot de passe incorrect")

		repo.On("RevokeAllRefreshTokensForUser", "U").Return(errors.New("rev")).Once()
		assert.EqualError(t, srv.DeleteAccount("U", req), "rev")

		repo.On("RevokeAllRefreshTokensForUser", "U").Return(nil)
		repo.On("DeleteUser", "U").Return(errors.New("del")).Once()
		assert.EqualError(t, srv.DeleteAccount("U", req), "del")

		repo.On("DeleteUser", "U").Return(nil).Once()
		assert.NoError(t, srv.DeleteAccount("U", req))
	})
	t.Run("refresh token with unknown user", func(t *testing.T) {
		srv, repo, _ := newAuth(t)
		_, _, err := srv.RefreshAccessToken("garbage")
		assert.EqualError(t, err, "session expirée")
		_ = repo
	})
}

func TestOAuthLogin_FailureBranches(t *testing.T) {
	profile := googleProfile("new@b.co", true)

	t.Run("known account whose user vanished", func(t *testing.T) {
		srv, repo, _ := newAuth(t)
		repo.On("FindOAuthAccount", "google", "google-sub-1").Return(&models.OAuthAccount{UserID: "U"}, nil)
		repo.On("FindUserByID", "U").Return(nil, errors.New("none"))
		_, _, err := srv.LoginWithOAuth(profile)
		assert.EqualError(t, err, "compte introuvable")
	})
	t.Run("linking an existing account fails", func(t *testing.T) {
		srv, repo, _ := newAuth(t)
		repo.On("FindOAuthAccount", mock.Anything, mock.Anything).Return(nil, errors.New("none"))
		repo.On("FindGlobalByEmail", "new@b.co").Return(&models.User{ID: "U"}, nil)
		repo.On("CreateOAuthAccount", mock.Anything).Return(errors.New("link"))
		_, _, err := srv.LoginWithOAuth(profile)
		assert.EqualError(t, err, "link")
	})
	t.Run("creating the user fails", func(t *testing.T) {
		srv, repo, _ := newAuth(t)
		repo.On("FindOAuthAccount", mock.Anything, mock.Anything).Return(nil, errors.New("none"))
		repo.On("FindGlobalByEmail", "new@b.co").Return(nil, errors.New("none"))
		repo.On("CreateUser", mock.Anything).Return(errors.New("db"))
		_, _, err := srv.LoginWithOAuth(profile)
		assert.EqualError(t, err, "db")
	})
	t.Run("link after creation fails", func(t *testing.T) {
		srv, repo, _ := newAuth(t)
		repo.On("FindOAuthAccount", mock.Anything, mock.Anything).Return(nil, errors.New("none"))
		repo.On("FindGlobalByEmail", "new@b.co").Return(nil, errors.New("none"))
		repo.On("CreateUser", mock.Anything).Return(nil)
		repo.On("FindRoleBySlug", "user").Return(&models.Role{ID: 1}, nil)
		repo.On("AssignRoleToUser", mock.Anything, uint(1)).Return(nil)
		repo.On("CreateOAuthAccount", mock.Anything).Return(errors.New("link"))
		_, _, err := srv.LoginWithOAuth(profile)
		assert.EqualError(t, err, "link")
	})
}

func TestRoleService_Extra(t *testing.T) {
	repo := new(MockAuthRepository)
	srv := services.NewRoleService(repo)

	repo.On("FindUserByID", "gone").Return(nil, errors.New("none")).Once()
	assert.EqualError(t, srv.AssignRoleToUser("gone", 1), "utilisateur introuvable")

	repo.On("FindUserByID", "U").Return(&models.User{ID: "U"}, nil)
	repo.On("FindRoleByID", uint(7)).Return(nil, errors.New("none")).Once()
	assert.EqualError(t, srv.AssignRoleToUser("U", 7), "rôle introuvable")

	repo.On("FindRoleByID", uint(1)).Return(&models.Role{ID: 1}, nil)
	repo.On("AssignRoleToUser", "U", uint(1)).Return(nil)
	assert.NoError(t, srv.AssignRoleToUser("U", 1))

	repo.On("GetAllRoles").Return([]models.Role{{ID: 1}, {ID: 2}}, nil)
	roles, err := srv.GetAllRoles()
	assert.NoError(t, err)
	assert.Len(t, roles, 2)

	repo.On("FindRoleBySlug", "admin").Return(&models.Role{ID: 5, Slug: "admin"}, nil)
	role, err := srv.GetRoleBySlug("admin")
	assert.NoError(t, err)
	assert.Equal(t, uint(5), role.ID)
}

func TestUserAdminService_PromoteUserToAdmin(t *testing.T) {
	t.Run("unknown user", func(t *testing.T) {
		repo := new(MockAuthRepository)
		repo.On("FindUserByID", "U").Return(nil, errors.New("none"))
		assert.Error(t, services.NewUserAdminService(repo).PromoteUserToAdmin("U"))
	})
	t.Run("existing admin role", func(t *testing.T) {
		repo := new(MockAuthRepository)
		repo.On("FindUserByID", "U").Return(&models.User{ID: "U"}, nil)
		repo.On("FindRoleByName", "admin").Return(&models.Role{ID: 2}, nil)
		repo.On("AssignRoleToUser", "U", uint(2)).Return(nil)
		assert.NoError(t, services.NewUserAdminService(repo).PromoteUserToAdmin("U"))
	})
	t.Run("admin role is created when missing", func(t *testing.T) {
		repo := new(MockAuthRepository)
		repo.On("FindUserByID", "U").Return(&models.User{ID: "U"}, nil)
		repo.On("FindRoleByName", "admin").Return(nil, errors.New("none")).Once()
		repo.On("CreateRole", mock.Anything).Return(nil)
		repo.On("FindRoleByName", "admin").Return(&models.Role{ID: 8}, nil).Once()
		repo.On("AssignRoleToUser", "U", uint(8)).Return(nil)
		assert.NoError(t, services.NewUserAdminService(repo).PromoteUserToAdmin("U"))
	})
	t.Run("role creation fails", func(t *testing.T) {
		repo := new(MockAuthRepository)
		repo.On("FindUserByID", "U").Return(&models.User{ID: "U"}, nil)
		repo.On("FindRoleByName", "admin").Return(nil, errors.New("none"))
		repo.On("CreateRole", mock.Anything).Return(errors.New("db"))
		assert.EqualError(t, services.NewUserAdminService(repo).PromoteUserToAdmin("U"), "db")
	})
}
