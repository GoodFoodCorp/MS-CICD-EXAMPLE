package controllers

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/go-playground/validator/v10"
	"github.com/stretchr/testify/assert"
)

func TestCapitalize(t *testing.T) {
	assert.Equal(t, "", capitalize(""))
	assert.Equal(t, "Le mot de passe", capitalize("le mot de passe"))
	assert.Equal(t, "Éa", capitalize("Éa"))
	assert.Equal(t, "1a", capitalize("1a"))
}

func TestBindingMessage(t *testing.T) {
	v := validator.New()
	type req struct {
		Email    string `validate:"required,email"`
		Password string `validate:"min=8"`
		Token    string `validate:"max=3"`
		Other    string `validate:"eq=x"`
	}
	msg := func(r req) string { return bindingMessage(v.Struct(r)) }

	assert.Equal(t, "Merci de renseigner l'adresse email.", msg(req{}))
	assert.Equal(t, "L'adresse email n'est pas valide.", msg(req{Email: "nope"}))
	assert.Equal(t, "Le mot de passe doit faire au moins 8 caractères.", msg(req{Email: "a@b.co", Password: "x"}))
	assert.Equal(t, "Le lien est trop long.", msg(req{Email: "a@b.co", Password: "12345678", Token: "toolong"}))
	assert.Equal(t, "Other n'est pas valide.", msg(req{Email: "a@b.co", Password: "12345678", Token: "ok"}))
	assert.Equal(t, "Requête invalide.", bindingMessage(errors.New("boom")))
}

func TestInternalError_HidesTheCause(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/x", nil)
	internalError(c, errors.New("password authentication failed for user db"))
	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.NotContains(t, w.Body.String(), "password authentication")
	assert.Contains(t, w.Body.String(), "Erreur interne")
}

func TestOAuthHelpers(t *testing.T) {
	t.Setenv("FRONTEND_URL", "")
	assert.Equal(t, "http://localhost:3000", frontendURL())
	assert.False(t, isSecureCookie())
	t.Setenv("FRONTEND_URL", "https://front.example/")
	assert.Equal(t, "https://front.example", frontendURL())
	assert.True(t, isSecureCookie())

	a, err := randomState()
	assert.NoError(t, err)
	b, _ := randomState()
	assert.Len(t, a, 64)
	assert.NotEqual(t, a, b)
}
