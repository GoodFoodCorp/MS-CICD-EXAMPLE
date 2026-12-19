package services

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func fakeIDToken(payload string) string {
	return "h." + base64.RawURLEncoding.EncodeToString([]byte(payload)) + ".s"
}

// providerServer simule le endpoint token et userinfo d'un fournisseur.
func providerServer(t *testing.T, tokenBody string, tokenStatus int, userInfo string, userStatus int) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		assert.Equal(t, "authorization_code", r.PostForm.Get("grant_type"))
		assert.Equal(t, "the-code", r.PostForm.Get("code"))
		w.WriteHeader(tokenStatus)
		_, _ = w.Write([]byte(tokenBody))
	})
	mux.HandleFunc("/userinfo", func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer at-1", r.Header.Get("Authorization"))
		w.WriteHeader(userStatus)
		_, _ = w.Write([]byte(userInfo))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func stubProvider(t *testing.T, base string, trusted bool) {
	t.Helper()
	original := providerCatalog["google"]
	providerCatalog["google"] = func() providerConfig {
		cfg := original()
		cfg.TokenURL = base + "/token"
		cfg.UserInfoURL = base + "/userinfo"
		cfg.EmailIsTrusted = trusted
		return cfg
	}
	t.Cleanup(func() { providerCatalog["google"] = original })
	t.Setenv("GOOGLE_CLIENT_ID", "id")
	t.Setenv("GOOGLE_CLIENT_SECRET", "secret")
}

func TestExchangeCode(t *testing.T) {
	good := `{"access_token":"at-1"}`
	cases := []struct {
		name       string
		tokenBody  string
		userInfo   string
		userStatus int
		trusted    bool
		wantErr    string
		wantEmail  string
		wantVerif  bool
	}{
		{"verified google profile", good, `{"sub":"s1","email":"Marie@Example.com","email_verified":true,"name":"Marie"}`, 200, false, "", "marie@example.com", true},
		{"string claim is normalised", good, `{"sub":"s1","email":"a@b.c","email_verified":"true"}`, 200, false, "", "a@b.c", true},
		{"unverified stays unverified", good, `{"sub":"s1","email":"a@b.c","email_verified":false}`, 200, false, "", "a@b.c", false},
		{"trusted tenant verifies", good, `{"sub":"s1","email":"a@b.c"}`, 200, true, "", "a@b.c", true},
		{"preferred_username fallback", good, `{"sub":"s1","preferred_username":"U@B.C"}`, 200, false, "", "u@b.c", false},
		{"idtoken edov verifies", `{"access_token":"at-1","id_token":"` + fakeIDToken(`{"xms_edov":"1"}`) + `"}`, `{"sub":"s1","email":"a@b.c"}`, 200, false, "", "a@b.c", true},
		{"provider error", `{"error":"invalid_grant","error_description":"expired"}`, "", 200, false, "invalid_grant : expired", "", false},
		{"no token", `{}`, "", 200, false, "aucun jeton", "", false},
		{"unreadable token response", `not json`, "", 200, false, "illisible", "", false},
		{"userinfo http error", good, `{}`, 500, false, "500", "", false},
		{"userinfo unreadable", good, `nope`, 200, false, "profil illisible", "", false},
		{"userinfo without email", good, `{"sub":"s1"}`, 200, false, "pas renvoyé d'email", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := providerServer(t, tc.tokenBody, 200, tc.userInfo, tc.userStatus)
			stubProvider(t, srv.URL, tc.trusted)
			profile, err := NewOAuthService().ExchangeCode("google", "the-code")
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, "google", profile.Provider)
			assert.Equal(t, tc.wantEmail, profile.Email)
			assert.Equal(t, tc.wantVerif, profile.EmailVerified)
		})
	}
}

func TestExchangeCode_Unreachable(t *testing.T) {
	srv := providerServer(t, "{}", 200, "{}", 200)
	stubProvider(t, srv.URL, false)
	srv.Close()
	_, err := NewOAuthService().ExchangeCode("google", "the-code")
	assert.ErrorContains(t, err, "échange du code impossible")
}

func TestExchangeCode_UnconfiguredProvider(t *testing.T) {
	t.Setenv("GOOGLE_CLIENT_ID", "")
	_, err := NewOAuthService().ExchangeCode("google", "c")
	assert.ErrorContains(t, err, "non configuré")
	_, err = NewOAuthService().ExchangeCode("nope", "c")
	assert.ErrorContains(t, err, "inconnu")
}

func TestFetchUserInfo_Unreachable(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	s := &oauthService{http: &http.Client{Timeout: time.Second}}
	_, err := s.fetchUserInfo(providerConfig{UserInfoURL: srv.URL}, "x")
	assert.ErrorContains(t, err, "profil illisible")
	_, err = s.fetchUserInfo(providerConfig{UserInfoURL: "://bad"}, "x")
	assert.Error(t, err)
}

func TestEmailDomainOwnerVerified(t *testing.T) {
	assert.True(t, emailDomainOwnerVerified(fakeIDToken(`{"xms_edov":true}`)))
	assert.True(t, emailDomainOwnerVerified(fakeIDToken(`{"xms_edov":"true"}`)))
	assert.False(t, emailDomainOwnerVerified(fakeIDToken(`{"xms_edov":false}`)))
	assert.False(t, emailDomainOwnerVerified(fakeIDToken(`{"xms_edov":3}`)))
	assert.False(t, emailDomainOwnerVerified(fakeIDToken(`not json`)))
	assert.False(t, emailDomainOwnerVerified("only.two"))
	assert.False(t, emailDomainOwnerVerified("a.!!!.c"))
	assert.False(t, emailDomainOwnerVerified(""))
}

func TestProviderTrustsEmail(t *testing.T) {
	t.Setenv("MICROSOFT_TENANT_ID", "")
	assert.False(t, ProviderTrustsEmail("microsoft"))
	t.Setenv("MICROSOFT_TENANT_ID", "my-tenant")
	assert.True(t, ProviderTrustsEmail("microsoft"))
	assert.False(t, ProviderTrustsEmail("unknown"))
}

func TestRedirectURI(t *testing.T) {
	t.Setenv("OAUTH_REDIRECT_BASE_URL", "")
	assert.Equal(t, "http://localhost:3000/api/auth/oauth/google/callback", RedirectURI("google"))
	t.Setenv("OAUTH_REDIRECT_BASE_URL", "https://app.example/")
	assert.Equal(t, "https://app.example/api/auth/oauth/google/callback", RedirectURI("google"))
}

func TestFetchRestaurantsBySlug(t *testing.T) {
	status := 200
	body := `[{"id":"r1","name":"Rep","slug":"default","isActive":true}]`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/restaurants", r.URL.Path)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	t.Setenv("FRANCHISE_SERVICE_URL", srv.URL)

	got, err := FetchRestaurantsBySlug()
	require.NoError(t, err)
	assert.Equal(t, "r1", got["default"].ID)

	status = 503
	_, err = FetchRestaurantsBySlug()
	assert.ErrorContains(t, err, "503")

	status, body = 200, "garbage"
	_, err = FetchRestaurantsBySlug()
	assert.Error(t, err)

	srv.Close()
	_, err = FetchRestaurantsBySlug()
	assert.Error(t, err)
}

func TestCallUserService(t *testing.T) {
	var gotKey, gotMethod, gotPath string
	status := 204
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey, gotMethod, gotPath = r.Header.Get("X-Service-Key"), r.Method, r.URL.Path
		w.WriteHeader(status)
	}))
	defer srv.Close()
	t.Setenv("USER_SERVICE_URL", srv.URL)
	t.Setenv("SERVICE_API_KEY", "k")

	NotifyUserServiceProfileCreation("u1")
	assert.Equal(t, "k", gotKey)
	assert.Equal(t, http.MethodPost, gotMethod)
	assert.Equal(t, "/internal/profiles", gotPath)

	status = 500
	NotifyUserServiceProfileCreation("u1") // échec journalisé, sans panique
	assert.Error(t, callUserService(http.MethodGet, "/x", nil))
	assert.Error(t, callUserService("BAD METHOD", "/x", nil))
}

func TestUserServiceURLDefault(t *testing.T) {
	t.Setenv("USER_SERVICE_URL", "")
	assert.Equal(t, "http://user-service:8087", userServiceURL())
}

func TestNotifyUserServiceErasure_RetriesThenSucceeds(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodDelete, r.Method)
		assert.Equal(t, "/internal/profiles/a%2Fb", r.URL.EscapedPath())
		if atomic.AddInt32(&calls, 1) < 2 {
			w.WriteHeader(500)
			return
		}
		w.WriteHeader(204)
	}))
	defer srv.Close()
	t.Setenv("USER_SERVICE_URL", srv.URL)
	NotifyUserServiceErasure("a/b")
	assert.EqualValues(t, 2, atomic.LoadInt32(&calls))
}

func TestEmailService_NotConfigured(t *testing.T) {
	t.Setenv("SMTP_HOST", "")
	t.Setenv("FRONTEND_URL", "https://front.example/")

	t.Setenv("ENV", "development")
	svc := NewEmailService()
	assert.NoError(t, svc.SendVerificationEmail("a@b.c", "t k"))
	assert.NoError(t, svc.SendPasswordResetEmail("a@b.c", "tok"))

	t.Setenv("ENV", "production")
	svc = NewEmailService()
	assert.ErrorContains(t, svc.SendVerificationEmail("a@b.c", "tok"), "SMTP_HOST")
	assert.ErrorContains(t, svc.SendPasswordResetEmail("a@b.c", "tok"), "SMTP_HOST")
}

func TestEmailService_SendFailsWithoutServer(t *testing.T) {
	t.Setenv("SMTP_HOST", "127.0.0.1")
	t.Setenv("SMTP_PORT", "1")
	t.Setenv("SMTP_SENDER", "no-reply@goodfood.test")
	err := NewEmailService().SendPasswordResetEmail("a@b.c", "tok")
	assert.Error(t, err)
}

func TestFrontendBaseURL(t *testing.T) {
	t.Setenv("FRONTEND_URL", "")
	assert.Equal(t, "http://localhost:3000", frontendBaseURL())
	t.Setenv("FRONTEND_URL", "https://f.example//")
	assert.True(t, strings.HasPrefix(frontendBaseURL(), "https://f.example"))
	assert.False(t, strings.HasSuffix(frontendBaseURL(), "/"))
}
