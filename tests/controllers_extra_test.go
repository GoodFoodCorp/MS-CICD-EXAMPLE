package tests

import (
	"auth-service/internal/models"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
)

func TestRoleController_GetRoleBySlug(t *testing.T) {
	t.Run("found", func(t *testing.T) {
		m := new(MockRoleService)
		m.On("GetRoleBySlug", "admin").Return(&models.Role{ID: 1, Name: "admin", Slug: "admin"}, nil)
		w := httptest.NewRecorder()
		req, _ := http.NewRequest("GET", "/api/admin/roles/slug/admin", nil)
		SetupRoleRouter(m).ServeHTTP(w, req)
		assert.Equal(t, http.StatusOK, w.Code)
		assert.Contains(t, w.Body.String(), `"slug":"admin"`)
	})
	t.Run("not found", func(t *testing.T) {
		m := new(MockRoleService)
		m.On("GetRoleBySlug", "zzz").Return(nil, errors.New("nope"))
		w := httptest.NewRecorder()
		req, _ := http.NewRequest("GET", "/api/admin/roles/slug/zzz", nil)
		SetupRoleRouter(m).ServeHTTP(w, req)
		assert.Equal(t, http.StatusNotFound, w.Code)
	})
}

func TestAdminController_SetUserAccess_BadInputAndFailure(t *testing.T) {
	m := new(MockUserAdminService)
	r := SetupAdminRouter(m)

	w := httptest.NewRecorder()
	req, _ := http.NewRequest("PUT", "/api/admin/users/U1/role", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	m.AssertNotCalled(t, "SetUserAccess", mock.Anything, mock.Anything, mock.Anything, mock.Anything)

	m.On("SetUserAccess", "U1", "U2", "user", "").Return(nil, errors.New("db down")).Once()
	w = httptest.NewRecorder()
	req, _ = http.NewRequest("PUT", "/api/admin/users/U2/role", strings.NewReader(`{"role":"user"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.NotContains(t, w.Body.String(), "db down")
}

func TestProfileController_BadBodies(t *testing.T) {
	for _, tc := range []struct{ method, body, want string }{
		{"PUT", `{}`, "Merci de renseigner"},
		{"DELETE", `{}`, "Merci de renseigner"},
	} {
		svc := new(MockAuthService)
		r := SetupProfileRouterWithService(svc)
		path := "/api/user/me"
		if tc.method == "PUT" {
			path += "/password"
		}
		w := httptest.NewRecorder()
		req, _ := http.NewRequest(tc.method, path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		assert.Equal(t, http.StatusBadRequest, w.Code, tc.method)
		assert.Contains(t, w.Body.String(), tc.want)
	}
}
