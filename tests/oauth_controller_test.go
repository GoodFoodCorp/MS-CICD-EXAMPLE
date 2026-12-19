package tests

import (
	"auth-service/internal/controllers"
	"auth-service/internal/models"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
)

type MockOAuthService struct{ mock.Mock }

func (m *MockOAuthService) EnabledProviders() []models.OAuthProviderInfo {
	return m.Called().Get(0).([]models.OAuthProviderInfo)
}
func (m *MockOAuthService) IsEnabled(p string) bool { return m.Called(p).Bool(0) }
func (m *MockOAuthService) AuthorizeURL(p, s string) (string, error) {
	a := m.Called(p, s)
	return a.String(0), a.Error(1)
}
func (m *MockOAuthService) ExchangeCode(p, c string) (*models.OAuthProfile, error) {
	a := m.Called(p, c)
	if a.Get(0) == nil {
		return nil, a.Error(1)
	}
	return a.Get(0).(*models.OAuthProfile), a.Error(1)
}

func oauthRouter(o *MockOAuthService, a *MockAuthService) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	ctrl := controllers.NewOAuthController(o, a)
	r.GET("/oauth/providers", ctrl.Providers)
	r.GET("/oauth/:provider", ctrl.Start)
	r.GET("/oauth/:provider/callback", ctrl.Callback)
	return r
}

func get(r *gin.Engine, target string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodGet, target, nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	r.ServeHTTP(w, req)
	return w
}

func TestOAuthController_Providers(t *testing.T) {
	o := new(MockOAuthService)
	o.On("EnabledProviders").Return([]models.OAuthProviderInfo{{Provider: "google", Label: "Google"}})
	w := get(oauthRouter(o, new(MockAuthService)), "/oauth/providers")
	assert.Equal(t, http.StatusOK, w.Code)
	assert.JSONEq(t, `[{"provider":"google","label":"Google"}]`, w.Body.String())
}

func TestOAuthController_Start(t *testing.T) {
	t.Setenv("FRONTEND_URL", "https://front.example")

	t.Run("disabled provider", func(t *testing.T) {
		o := new(MockOAuthService)
		o.On("IsEnabled", "google").Return(false)
		w := get(oauthRouter(o, new(MockAuthService)), "/oauth/google")
		assert.Equal(t, http.StatusNotFound, w.Code)
		assert.Empty(t, w.Result().Cookies())
	})
	t.Run("authorize url error", func(t *testing.T) {
		o := new(MockOAuthService)
		o.On("IsEnabled", "google").Return(true)
		o.On("AuthorizeURL", "google", mock.Anything).Return("", errors.New("bad"))
		w := get(oauthRouter(o, new(MockAuthService)), "/oauth/google")
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})
	t.Run("redirects with a state cookie", func(t *testing.T) {
		o := new(MockOAuthService)
		o.On("IsEnabled", "google").Return(true)
		var state string
		o.On("AuthorizeURL", "google", mock.Anything).Run(func(a mock.Arguments) { state = a.String(1) }).
			Return("https://idp.example/auth", nil)
		w := get(oauthRouter(o, new(MockAuthService)), "/oauth/google")
		assert.Equal(t, http.StatusFound, w.Code)
		assert.Equal(t, "https://idp.example/auth", w.Header().Get("Location"))
		cookies := w.Result().Cookies()
		if assert.Len(t, cookies, 1) {
			c := cookies[0]
			assert.Equal(t, "oauth_state", c.Name)
			assert.Equal(t, state, c.Value)
			assert.True(t, c.HttpOnly)
			assert.True(t, c.Secure, "https front end means a Secure cookie")
			assert.Equal(t, http.SameSiteLaxMode, c.SameSite)
		}
	})
}

func TestOAuthController_Callback(t *testing.T) {
	t.Setenv("FRONTEND_URL", "https://front.example")
	state := &http.Cookie{Name: "oauth_state", Value: "st"}

	t.Run("provider error", func(t *testing.T) {
		w := get(oauthRouter(new(MockOAuthService), new(MockAuthService)), "/oauth/google/callback?error=access_denied")
		assert.Equal(t, "https://front.example/oauth/callback#error=access_denied", w.Header().Get("Location"))
	})
	t.Run("missing state cookie", func(t *testing.T) {
		w := get(oauthRouter(new(MockOAuthService), new(MockAuthService)), "/oauth/google/callback?state=st&code=c")
		assert.Contains(t, w.Header().Get("Location"), "#error=state_invalide")
	})
	t.Run("state mismatch", func(t *testing.T) {
		w := get(oauthRouter(new(MockOAuthService), new(MockAuthService)), "/oauth/google/callback?state=other&code=c", state)
		assert.Contains(t, w.Header().Get("Location"), "#error=state_invalide")
	})
	t.Run("missing code, state is consumed", func(t *testing.T) {
		w := get(oauthRouter(new(MockOAuthService), new(MockAuthService)), "/oauth/google/callback?state=st", state)
		assert.Contains(t, w.Header().Get("Location"), "#error=code_manquant")
		cookies := w.Result().Cookies()
		if assert.NotEmpty(t, cookies) {
			assert.Equal(t, -1, cookies[0].MaxAge)
		}
	})
	t.Run("exchange failure", func(t *testing.T) {
		o := new(MockOAuthService)
		o.On("ExchangeCode", "google", "c").Return(nil, errors.New("down"))
		w := get(oauthRouter(o, new(MockAuthService)), "/oauth/google/callback?state=st&code=c", state)
		assert.Contains(t, w.Header().Get("Location"), "#error=echange_impossible")
	})
	t.Run("login refused", func(t *testing.T) {
		o, a := new(MockOAuthService), new(MockAuthService)
		p := &models.OAuthProfile{Subject: "s", Email: "a@b.c"}
		o.On("ExchangeCode", "google", "c").Return(p, nil)
		a.On("LoginWithOAuth", p).Return("", "", errors.New("cet email est déjà utilisé"))
		w := get(oauthRouter(o, a), "/oauth/google/callback?state=st&code=c", state)
		loc := w.Header().Get("Location")
		assert.Contains(t, loc, "#error="+url.QueryEscape("cet email est déjà utilisé"))
		assert.NotContains(t, loc, "access_token")
	})
	t.Run("success puts tokens in the fragment", func(t *testing.T) {
		o, a := new(MockOAuthService), new(MockAuthService)
		p := &models.OAuthProfile{Subject: "s", Email: "a@b.c"}
		o.On("ExchangeCode", "google", "c").Return(p, nil)
		a.On("LoginWithOAuth", p).Return("acc+1", "ref/2", nil)
		w := get(oauthRouter(o, a), "/oauth/google/callback?state=st&code=c", state)
		assert.Equal(t, http.StatusFound, w.Code)
		loc := w.Header().Get("Location")
		assert.True(t, strings.HasPrefix(loc, "https://front.example/oauth/callback#access_token=acc%2B1&refresh_token=ref%2F2"), loc)
		assert.NotContains(t, strings.SplitN(loc, "#", 2)[0], "token", "tokens never travel in the query string")
	})
}
