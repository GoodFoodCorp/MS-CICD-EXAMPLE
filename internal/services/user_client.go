package services

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"time"
)

var userHTTPClient = &http.Client{Timeout: 5 * time.Second}

// erasureAttempts bounds the retries of a user data erasure.
const erasureAttempts = 5

func userServiceURL() string {
	if base := os.Getenv("USER_SERVICE_URL"); base != "" {
		return base
	}
	return "http://user-service:8087"
}

func reservationServiceURL() string {
	if base := os.Getenv("RESERVATION_SERVICE_URL"); base != "" {
		return base
	}
	return "http://reservation-service:8088"
}

// callUserService sends one internal call to user-service (X-Service-Key).
func callUserService(method, path string, body []byte) error {
	return callService("user-service", userServiceURL(), method, path, body)
}

// callService sends one internal call to another service (X-Service-Key).
func callService(service, base, method, path string, body []byte) error {
	req, err := http.NewRequest(method, base+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Service-Key", os.Getenv("SERVICE_API_KEY"))
	resp, err := userHTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("%s a retourné le status %d", service, resp.StatusCode)
	}
	return nil
}

// NotifyUserServiceProfileCreation appelle user-service pour créer un profil vierge
// après l'inscription. Appel non-bloquant (goroutine recommandée) : le profil
// est sinon créé à la volée au premier accès.
func NotifyUserServiceProfileCreation(userID string) {
	body, _ := json.Marshal(map[string]string{"user_id": userID})
	if err := callUserService(http.MethodPost, "/internal/profiles", body); err != nil {
		log.Printf("[WARN] Impossible de créer le profil dans user-service: %v", err)
	}
}

// NotifyUserServiceErasure demande à user-service d'effacer les données
// personnelles d'un compte supprimé (droit à l'effacement). Non bloquant
// (goroutine).
func NotifyUserServiceErasure(userID string) {
	path := "/internal/profiles/" + url.PathEscape(userID)
	retryErasure("user-service", userID, func() error {
		return callUserService(http.MethodDelete, path, nil)
	})
}

// NotifyReservationServiceErasure demande à reservation-service d'anonymiser
// les réservations du compte, qui gardent sinon le nom et le téléphone. Non
// bloquant (goroutine).
func NotifyReservationServiceErasure(userID string) {
	path := "/internal/customers/" + url.PathEscape(userID)
	retryErasure("reservation-service", userID, func() error {
		return callService("reservation-service", reservationServiceURL(), http.MethodDelete, path, nil)
	})
}

// retryErasure tente un effacement à quelques reprises, de plus en plus
// espacées, et signale celui qui reste à traiter à la main.
func retryErasure(service, userID string, erase func() error) {
	delay := time.Second
	for attempt := 1; attempt <= erasureAttempts; attempt++ {
		err := erase()
		if err == nil {
			return
		}
		log.Printf("[WARN] Effacement RGPD dans %s (essai %d/%d): %v", service, attempt, erasureAttempts, err)
		time.Sleep(delay)
		delay *= 2
	}
	log.Printf("[ERROR] Données de l'utilisateur %s non effacées dans %s: à traiter manuellement", userID, service)
}
