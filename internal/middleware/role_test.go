package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/repository"
)

func TestRequireRole(t *testing.T) {
	h := RequireRole("admin")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	for role, want := range map[string]int{"admin": 200, "client": 403, "": 403} {
		req := httptest.NewRequest("GET", "/", nil)
		if role != "" {
			req = req.WithContext(context.WithValue(req.Context(), userKey, &repository.User{Role: role}))
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("role %q: got %d want %d", role, rec.Code, want)
		}
	}
}
