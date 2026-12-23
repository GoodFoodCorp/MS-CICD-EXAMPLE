//go:build integration

package tests

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"auth-service/internal/controllers"
	"auth-service/internal/middleware"
	"auth-service/internal/repository"
	"auth-service/internal/services"
	"auth-service/internal/tokens"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const (
	fakePassword    = "Fake-Passw0rd-1"
	fakeNewPassword = "Fake-Passw0rd-2"
)

// silentMailer swallows emails: the tests read the tokens from the database.
type silentMailer struct{}

func (silentMailer) SendVerificationEmail(string, string) error  { return nil }
func (silentMailer) SendPasswordResetEmail(string, string) error { return nil }

// integrationEnv points the service at fake secrets and a stub user-service.
func integrationEnv(t *testing.T) {
	t.Helper()
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	t.Cleanup(stub.Close)
	t.Setenv("USER_SERVICE_URL", stub.URL)
	t.Setenv("JWT_SECRET", "fake-integration-secret-not-for-production")
	t.Setenv("JWT_REFRESH_SECRET", "")
	t.Setenv("COOKIE_SECURE", "false")
	t.Setenv("AUTO_VERIFY_EMAIL", "")
	// Register, OAuth sign-up and account deletion notify user-service from a
	// goroutine that reads USER_SERVICE_URL when it runs. Let those calls land
	// on this stub before the variable is restored (cleanups run last-in
	// first-out), or they would hit the stub of the next test.
	t.Cleanup(func() { time.Sleep(200 * time.Millisecond) })
}

// newIntegrationRouter wires the real controllers, services, middleware and
// repositories on a fresh schema, with the routes of cmd/main.go.
func newIntegrationRouter(t *testing.T) (*gin.Engine, repository.AuthRepository, *gorm.DB) {
	t.Helper()
	integrationEnv(t)
	gin.SetMode(gin.TestMode)
	repo, db := newMigratedRepo(t)

	authSvc := services.NewAuthService(repo, silentMailer{})
	adminSvc := services.NewUserAdminService(repo)
	authCtrl := controllers.NewAuthController(authSvc)
	adminCtrl := controllers.NewAdminController(adminSvc)
	profileCtrl := controllers.NewProfileController(authSvc)
	limits := middleware.NewRateLimits()

	r := gin.New()
	g := r.Group("/api/auth")
	g.POST("/register", limits.Sensitive, authCtrl.Register)
	g.POST("/login", limits.Sensitive, limits.Account, authCtrl.Login)
	g.GET("/verify-email", authCtrl.VerifyEmail)
	g.POST("/refresh", limits.Session, authCtrl.Refresh)
	g.POST("/logout", limits.Session, authCtrl.Logout)
	g.POST("/forgot-password", limits.Sensitive, limits.Account, authCtrl.ForgotPassword)
	g.POST("/reset-password", limits.Sensitive, authCtrl.ResetPassword)

	me := r.Group("/api/user")
	me.Use(middleware.AuthMiddleware())
	me.GET("/me", profileCtrl.GetProfile)
	me.DELETE("/me", profileCtrl.DeleteAccount)

	admin := r.Group("/api/admin")
	admin.Use(middleware.AuthMiddleware(), middleware.RequireRole("admin"))
	admin.PUT("/users/:id/role", adminCtrl.SetUserAccess)
	return r, repo, db
}

func call(r http.Handler, method, path string, body any, bearer string) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func decode(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &m), w.Body.String())
	return m
}

// registerAndLogin signs a customer up with auto-verification and logs in.
func registerAndLogin(t *testing.T, r http.Handler, email string) (userID, access, refresh string) {
	t.Helper()
	t.Setenv("AUTO_VERIFY_EMAIL", "true")
	reg := call(r, http.MethodPost, "/api/auth/register", gin.H{"email": email, "password": fakePassword}, "")
	require.Equal(t, http.StatusCreated, reg.Code, reg.Body.String())
	login := call(r, http.MethodPost, "/api/auth/login", gin.H{"email": email, "password": fakePassword}, "")
	require.Equal(t, http.StatusOK, login.Code, login.Body.String())
	body := decode(t, login)
	return decode(t, reg)["user_id"].(string), body["access_token"].(string), body["refresh_token"].(string)
}

func TestIntegration_HTTP_RegisterLoginRefreshLogout(t *testing.T) {
	r, repo, _ := newIntegrationRouter(t)
	userID, access, refresh := registerAndLogin(t, r, "Flow@Example.test")

	// Email is normalised, the customer role is attached.
	u, err := repo.FindUserByID(userID)
	require.NoError(t, err)
	assert.Equal(t, "flow@example.test", u.Email)
	roles, err := repo.GetUserRoles(userID)
	require.NoError(t, err)
	require.Len(t, roles, 1)
	assert.Equal(t, "user", roles[0].Slug)

	// The access token opens a protected route.
	me := call(r, http.MethodGet, "/api/user/me", nil, access)
	assert.Equal(t, http.StatusOK, me.Code, me.Body.String())
	assert.Equal(t, http.StatusUnauthorized, call(r, http.MethodGet, "/api/user/me", nil, "").Code)
	assert.Equal(t, http.StatusUnauthorized, call(r, http.MethodGet, "/api/user/me", nil, refresh).Code, "a refresh token is not an access token")

	// Refresh rotates: new pair, old refresh token now dead (replay refused).
	rot := call(r, http.MethodPost, "/api/auth/refresh", gin.H{"refresh_token": refresh}, "")
	require.Equal(t, http.StatusOK, rot.Code, rot.Body.String())
	newRefresh := decode(t, rot)["refresh_token"].(string)
	assert.NotEqual(t, refresh, newRefresh)
	assert.Equal(t, http.StatusUnauthorized, call(r, http.MethodPost, "/api/auth/refresh", gin.H{"refresh_token": refresh}, "").Code, "replaying a rotated token fails")
	assert.Equal(t, http.StatusUnauthorized, call(r, http.MethodPost, "/api/auth/refresh", gin.H{"refresh_token": access}, "").Code, "an access token cannot refresh")
	assert.Equal(t, http.StatusUnauthorized, call(r, http.MethodPost, "/api/auth/refresh", nil, "").Code)

	// Logout revokes the current refresh token.
	out := call(r, http.MethodPost, "/api/auth/logout", gin.H{"refresh_token": newRefresh}, "")
	assert.Equal(t, http.StatusOK, out.Code)
	assert.Equal(t, http.StatusUnauthorized, call(r, http.MethodPost, "/api/auth/refresh", gin.H{"refresh_token": newRefresh}, "").Code)
}

func TestIntegration_HTTP_RegisterRules(t *testing.T) {
	r, _, _ := newIntegrationRouter(t)
	t.Setenv("AUTO_VERIFY_EMAIL", "true")

	assert.Equal(t, http.StatusCreated, call(r, http.MethodPost, "/api/auth/register", gin.H{"email": "dup@example.test", "password": fakePassword}, "").Code)
	assert.Equal(t, http.StatusConflict, call(r, http.MethodPost, "/api/auth/register", gin.H{"email": "DUP@example.test", "password": fakePassword}, "").Code, "case-insensitive duplicate")
	assert.Equal(t, http.StatusBadRequest, call(r, http.MethodPost, "/api/auth/register", gin.H{"email": "weak@example.test", "password": "alllowercase"}, "").Code, "weak password")
	assert.Equal(t, http.StatusBadRequest, call(r, http.MethodPost, "/api/auth/register", gin.H{"email": "not-an-email", "password": fakePassword}, "").Code)

	// A body cannot self-assign a role or a restaurant.
	call(r, http.MethodPost, "/api/auth/register", gin.H{"email": "sneaky@example.test", "password": fakePassword, "role": "admin", "tenant_id": "x"}, "")
	login := call(r, http.MethodPost, "/api/auth/login", gin.H{"email": "sneaky@example.test", "password": fakePassword}, "")
	require.Equal(t, http.StatusOK, login.Code)
	assert.Equal(t, http.StatusForbidden, call(r, http.MethodPut, "/api/admin/users/x/role", gin.H{"role": "admin"}, decode(t, login)["access_token"].(string)).Code)
}

func TestIntegration_HTTP_LoginRefusals(t *testing.T) {
	r, _, _ := newIntegrationRouter(t)
	_, _, _ = registerAndLogin(t, r, "ok@example.test")

	assert.Equal(t, http.StatusUnauthorized, call(r, http.MethodPost, "/api/auth/login", gin.H{"email": "ok@example.test", "password": "Wrong-Passw0rd-9"}, "").Code)
	assert.Equal(t, http.StatusUnauthorized, call(r, http.MethodPost, "/api/auth/login", gin.H{"email": "ghost@example.test", "password": fakePassword}, "").Code)
}

func TestIntegration_HTTP_EmailVerificationGate(t *testing.T) {
	r, _, db := newIntegrationRouter(t)

	reg := call(r, http.MethodPost, "/api/auth/register", gin.H{"email": "gate@example.test", "password": fakePassword}, "")
	require.Equal(t, http.StatusCreated, reg.Code, reg.Body.String())
	assert.Equal(t, true, decode(t, reg)["email_verification_required"])
	userID := decode(t, reg)["user_id"].(string)

	assert.Equal(t, http.StatusUnauthorized, call(r, http.MethodPost, "/api/auth/login", gin.H{"email": "gate@example.test", "password": fakePassword}, "").Code, "unverified accounts cannot sign in")

	// The token is stored by Register; read it back the way the email link would carry it.
	var token string
	require.NoError(t, db.Raw("SELECT token FROM email_verification_tokens WHERE user_id = ?", userID).Scan(&token).Error)
	require.NotEmpty(t, token)

	assert.Equal(t, http.StatusBadRequest, call(r, http.MethodGet, "/api/auth/verify-email?token=wrong", nil, "").Code)
	assert.Equal(t, http.StatusOK, call(r, http.MethodGet, "/api/auth/verify-email?token="+token, nil, "").Code)
	assert.Equal(t, http.StatusBadRequest, call(r, http.MethodGet, "/api/auth/verify-email?token="+token, nil, "").Code, "single use")
	assert.Equal(t, http.StatusOK, call(r, http.MethodPost, "/api/auth/login", gin.H{"email": "gate@example.test", "password": fakePassword}, "").Code)
}

func TestIntegration_HTTP_PasswordResetFlow(t *testing.T) {
	r, _, db := newIntegrationRouter(t)
	userID, _, _ := registerAndLogin(t, r, "reset@example.test")

	assert.Equal(t, http.StatusOK, call(r, http.MethodPost, "/api/auth/forgot-password", gin.H{"email": "reset@example.test"}, "").Code)
	assert.Equal(t, http.StatusOK, call(r, http.MethodPost, "/api/auth/forgot-password", gin.H{"email": "ghost@example.test"}, "").Code, "no account enumeration")

	var token string
	require.NoError(t, db.Raw("SELECT token FROM password_reset_tokens WHERE user_id = ?", userID).Scan(&token).Error)
	require.NotEmpty(t, token)

	reset := func(pw string) int {
		return call(r, http.MethodPost, "/api/auth/reset-password", gin.H{"token": token, "new_password": pw, "confirm_password": pw}, "").Code
	}
	assert.Equal(t, http.StatusBadRequest, reset(fakePassword), "cannot reuse the current password")
	assert.Equal(t, http.StatusOK, reset(fakeNewPassword))
	assert.Equal(t, http.StatusBadRequest, reset("Fake-Passw0rd-3"), "the token is used up")

	assert.Equal(t, http.StatusUnauthorized, call(r, http.MethodPost, "/api/auth/login", gin.H{"email": "reset@example.test", "password": fakePassword}, "").Code)
	assert.Equal(t, http.StatusOK, call(r, http.MethodPost, "/api/auth/login", gin.H{"email": "reset@example.test", "password": fakeNewPassword}, "").Code)
}

func TestIntegration_HTTP_AdminChangesRoleAndRevokesSessions(t *testing.T) {
	r, repo, _ := newIntegrationRouter(t)
	adminID, _, _ := registerAndLogin(t, r, "boss@example.test")
	adminRole, err := repo.FindRoleBySlug("admin")
	require.NoError(t, err)
	require.NoError(t, repo.SetUserAccess(adminID, adminRole.ID, nil))
	// Roles are baked in the access token: log in again to get an admin one.
	adminLogin := decode(t, call(r, http.MethodPost, "/api/auth/login", gin.H{"email": "boss@example.test", "password": fakePassword}, ""))
	adminToken := adminLogin["access_token"].(string)

	staffID, _, staffRefresh := registerAndLogin(t, r, "staff@example.test")

	tenant := "00000000-0000-4000-8000-0000000000bb"
	path := "/api/admin/users/" + staffID + "/role"
	assert.Equal(t, http.StatusBadRequest, call(r, http.MethodPut, path, gin.H{"role": "manager"}, adminToken).Code, "a manager needs a restaurant")
	assert.Equal(t, http.StatusBadRequest, call(r, http.MethodPut, path, gin.H{"role": "root"}, adminToken).Code)
	assert.Equal(t, http.StatusNotFound, call(r, http.MethodPut, "/api/admin/users/nope/role", gin.H{"role": "user"}, adminToken).Code)
	assert.Equal(t, http.StatusForbidden, call(r, http.MethodPut, "/api/admin/users/"+adminID+"/role", gin.H{"role": "user"}, adminToken).Code, "no self-demotion")
	assert.Equal(t, http.StatusOK, call(r, http.MethodPut, path, gin.H{"role": "manager", "restaurant_id": tenant}, adminToken).Code)

	roles, err := repo.GetUserRoles(staffID)
	require.NoError(t, err)
	require.Len(t, roles, 1)
	assert.Equal(t, "manager", roles[0].Slug)
	assert.Equal(t, http.StatusUnauthorized, call(r, http.MethodPost, "/api/auth/refresh", gin.H{"refresh_token": staffRefresh}, "").Code, "role change revoked the old session")

	again := decode(t, call(r, http.MethodPost, "/api/auth/login", gin.H{"email": "staff@example.test", "password": fakePassword}, ""))
	claims, err := tokens.MustFromEnv().ParseAccess(again["access_token"].(string))
	require.NoError(t, err)
	assert.Equal(t, tenant, claims["tenant_id"])
}

func TestIntegration_HTTP_DeleteAccountErasesAndFreesEmail(t *testing.T) {
	r, repo, _ := newIntegrationRouter(t)
	userID, access, _ := registerAndLogin(t, r, "bye@example.test")

	assert.Equal(t, http.StatusBadRequest, call(r, http.MethodDelete, "/api/user/me", gin.H{"password": "Wrong-Passw0rd-9"}, access).Code)
	assert.Equal(t, http.StatusOK, call(r, http.MethodDelete, "/api/user/me", gin.H{"password": fakePassword}, access).Code)

	_, err := repo.FindUserByID(userID)
	assert.Error(t, err)
	assert.Equal(t, http.StatusUnauthorized, call(r, http.MethodPost, "/api/auth/login", gin.H{"email": "bye@example.test", "password": fakePassword}, "").Code)
	assert.Equal(t, http.StatusCreated, call(r, http.MethodPost, "/api/auth/register", gin.H{"email": "bye@example.test", "password": fakePassword}, "").Code, "address can be reused")
}

func TestIntegration_HTTP_LoginRateLimitPerAccount(t *testing.T) {
	r, _, _ := newIntegrationRouter(t)
	var last int
	for i := int64(0); i < middleware.AccountRate.Limit+1; i++ {
		last = call(r, http.MethodPost, "/api/auth/login", gin.H{"email": "target@example.test", "password": "whatever"}, "").Code
	}
	assert.Equal(t, http.StatusTooManyRequests, last)
	assert.Equal(t, http.StatusUnauthorized, call(r, http.MethodPost, "/api/auth/login", gin.H{"email": "someone-else@example.test", "password": "whatever"}, "").Code, "other accounts are not throttled")
}
