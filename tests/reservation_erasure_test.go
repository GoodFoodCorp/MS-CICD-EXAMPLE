package tests

import (
	"auth-service/internal/models"
	"auth-service/internal/services"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
)

// Supprimer son compte doit aussi prévenir le service des réservations, qui
// garde le nom et le téléphone.
func TestDeleteAccount_ErasesReservationData(t *testing.T) {
	calls := make(chan string, 1)
	reservations := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls <- r.Method + " " + r.URL.Path + " " + r.Header.Get("X-Service-Key")
		w.WriteHeader(http.StatusOK)
	}))
	defer reservations.Close()
	users := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer users.Close()
	t.Setenv("RESERVATION_SERVICE_URL", reservations.URL)
	t.Setenv("USER_SERVICE_URL", users.URL)
	t.Setenv("SERVICE_API_KEY", "svc")

	repo, _ := isolatedRepo(t)
	hash, err := bcrypt.GenerateFromPassword([]byte("OldPass123"), bcrypt.MinCost)
	require.NoError(t, err)
	user := &models.User{Email: "erase@t.com", Password: string(hash), IsEmailVerified: true}
	require.NoError(t, repo.CreateUser(user))

	srv := services.NewAuthService(repo, new(MockEmailService))
	require.NoError(t, srv.DeleteAccount(user.ID, &models.DeleteAccountRequest{Password: "OldPass123"}))

	select {
	case call := <-calls:
		assert.Equal(t, "DELETE /internal/customers/"+user.ID+" svc", call)
	case <-time.After(3 * time.Second):
		t.Fatal("le service des réservations n'a pas été prévenu")
	}
}
