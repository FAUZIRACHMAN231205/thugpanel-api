package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCSRF(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) })
	h := CSRF(ok)

	cases := []struct {
		name    string
		method  string
		cookies map[string]string
		header  string
		want    int
	}{
		{"GET selalu lolos", "GET", map[string]string{"access_token": "x"}, "", 200},
		{"POST tanpa cookie login lolos (webhook/Bearer)", "POST", nil, "", 200},
		{"POST cookie login tanpa header ditolak", "POST", map[string]string{"access_token": "x", "csrf_token": "abc"}, "", 403},
		{"POST header salah ditolak", "POST", map[string]string{"refresh_token": "x", "csrf_token": "abc"}, "xyz", 403},
		{"POST header benar lolos", "POST", map[string]string{"access_token": "x", "csrf_token": "abc"}, "abc", 200},
	}
	for _, c := range cases {
		req := httptest.NewRequest(c.method, "/", nil)
		for k, v := range c.cookies {
			req.AddCookie(&http.Cookie{Name: k, Value: v})
		}
		if c.header != "" {
			req.Header.Set("X-CSRF-Token", c.header)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != c.want {
			t.Errorf("%s: got %d want %d", c.name, rec.Code, c.want)
		}
	}
}
