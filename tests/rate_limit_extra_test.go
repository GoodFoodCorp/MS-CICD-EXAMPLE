package tests

import (
	"auth-service/internal/middleware"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/ulule/limiter/v3"
)

type brokenStore struct{}

func (brokenStore) Get(context.Context, string, limiter.Rate) (limiter.Context, error) {
	return limiter.Context{}, errors.New("store down")
}
func (brokenStore) Peek(context.Context, string, limiter.Rate) (limiter.Context, error) {
	return limiter.Context{}, errors.New("store down")
}
func (brokenStore) Reset(context.Context, string, limiter.Rate) (limiter.Context, error) {
	return limiter.Context{}, errors.New("store down")
}
func (brokenStore) Increment(context.Context, string, int64, limiter.Rate) (limiter.Context, error) {
	return limiter.Context{}, errors.New("store down")
}

func TestRateLimit_FailsOpenWhenTheStoreIsDown(t *testing.T) {
	gin.SetMode(gin.TestMode)
	limits := middleware.NewRateLimitsWithStore(brokenStore{})
	r := gin.New()
	r.POST("/login", limits.Sensitive, limits.Account, func(c *gin.Context) { c.Status(http.StatusOK) })
	w := post(r, "/login", "10.0.0.1:1", `{"email":"a@b.co"}`)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestRateLimit_AccountKeyIgnoresUnusableBodies(t *testing.T) {
	r, seen := limitsRouter()
	for _, body := range []string{``, `not json`, `{"email":"  "}`, `{}`} {
		for i := 0; i < 12; i++ {
			w := post(r, "/login", "10.0.0.1:1", body)
			assert.Equal(t, http.StatusOK, w.Code, "body %q must never be counted against an account", body)
		}
	}
	assert.Equal(t, `{}`, *seen)
}

func TestRateLimit_SensitiveBlocksOneAddressWithRetryAfter(t *testing.T) {
	r, _ := limitsRouter()
	var last *httptest.ResponseRecorder
	for i := 0; i < int(middleware.SensitiveRate.Limit)+5 && (last == nil || last.Code == http.StatusOK); i++ {
		last = post(r, "/login", "203.0.113.9:4000", `{"email":"u`+strings.Repeat("x", i)+`@b.co"}`)
	}
	assert.Equal(t, http.StatusTooManyRequests, last.Code)
	assert.NotEmpty(t, last.Header().Get("Retry-After"))
	assert.Contains(t, last.Body.String(), "Trop de tentatives")
}

func TestNewRateLimits_StoreSelection(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for name, url := range map[string]string{"memory": "", "invalid url": "://bad", "unreachable redis": "redis://127.0.0.1:1/0"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("REDIS_URL", url)
			limits := middleware.NewRateLimits()
			r := gin.New()
			r.POST("/refresh", limits.Session, func(c *gin.Context) { c.Status(http.StatusOK) })
			assert.Equal(t, http.StatusOK, post(r, "/refresh", "10.0.0.1:1", "").Code)
		})
	}
}

func TestTrustedProxies(t *testing.T) {
	t.Setenv("TRUSTED_PROXIES", "")
	defaults := middleware.TrustedProxies()
	assert.Contains(t, defaults, "10.0.0.0/8")
	assert.Contains(t, defaults, "::1/128")

	t.Setenv("TRUSTED_PROXIES", " 192.0.2.0/24 , ,198.51.100.7/32")
	assert.Equal(t, []string{"192.0.2.0/24", "198.51.100.7/32"}, middleware.TrustedProxies())
}
