package tests

import (
	"auth-service/internal/services"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNotifyUserServiceErasureCallsTheInternalRoute(t *testing.T) {
	var (
		mu        sync.Mutex
		path, key string
		deletes   int
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Des appels asynchrones d'autres tests (création de profil après une
		// inscription) peuvent arriver sur ce faux serveur : seule la route
		// d'effacement (DELETE) est retenue.
		if r.Method == http.MethodDelete {
			mu.Lock()
			path, key = r.URL.Path, r.Header.Get("X-Service-Key")
			deletes++
			mu.Unlock()
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	t.Setenv("USER_SERVICE_URL", srv.URL)
	t.Setenv("SERVICE_API_KEY", "svc")

	services.NotifyUserServiceErasure("U1")

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, 1, deletes)
	assert.Equal(t, "/internal/profiles/U1", path)
	assert.Equal(t, "svc", key)
}
