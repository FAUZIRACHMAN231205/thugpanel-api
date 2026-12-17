package handler

import (
	"context"
	"net/http"
	"time"

	"github.com/jmoiron/sqlx"

	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/httpx"
)

type HealthHandler struct {
	DB *sqlx.DB
}

// Health: GET /health — cek API hidup dan database bisa di-ping.
func (h *HealthHandler) Health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()

	if err := h.DB.PingContext(ctx); err != nil {
		// Detail error tidak dikirim ke client (bisa bocorkan info server).
		httpx.Error(w, http.StatusServiceUnavailable, "DB_UNAVAILABLE", "Database tidak dapat dihubungi")
		return
	}

	httpx.JSON(w, http.StatusOK, map[string]string{
		"status":   "ok",
		"database": "ok",
	})
}
