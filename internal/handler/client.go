package handler

import (
	"errors"
	"log"
	"net/http"
	"strconv"
	"time"
	"unicode"

	"github.com/go-chi/chi/v5"

	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/client"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/httpx"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/middleware"
)

// ClientHandler: endpoint dashboard client ThugPanel. Semua route ini
// berada di balik middleware Authenticate, dan user_id SELALU diambil dari
// token, tidak pernah dari URL/body.
type ClientHandler struct {
	Service *client.Service
}

// GET /api/services
func (h *ClientHandler) ListServices(w http.ResponseWriter, r *http.Request) {
	out, err := h.Service.ListServices(r.Context(), middleware.CurrentUser(r).ID)
	if err != nil {
		clientError(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, out)
}

// GET /api/services/{id}
func (h *ClientHandler) GetService(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r, "id")
	if !ok {
		return
	}
	out, err := h.Service.GetService(r.Context(), middleware.CurrentUser(r).ID, id)
	if err != nil {
		clientError(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, out)
}

// GET /api/invoices
func (h *ClientHandler) ListInvoices(w http.ResponseWriter, r *http.Request) {
	out, err := h.Service.ListInvoices(r.Context(), middleware.CurrentUser(r).ID)
	if err != nil {
		clientError(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, out)
}

// GET /api/services/{id}/databases
func (h *ClientHandler) ListDatabases(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r, "id")
	if !ok {
		return
	}
	out, err := h.Service.ListDatabases(r.Context(), middleware.CurrentUser(r).ID, id)
	if err != nil {
		clientError(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, out)
}

// POST /api/services/{id}/databases  body: {"name": "web"} -> u1001_web
func (h *ClientHandler) CreateDatabase(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r, "id")
	if !ok {
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, "INVALID_JSON", "Format request tidak valid")
		return
	}
	out, err := h.Service.CreateDatabase(r.Context(), middleware.CurrentUser(r).ID, id, req.Name)
	if err != nil {
		clientError(w, err)
		return
	}
	httpx.JSON(w, http.StatusCreated, out)
}

// DELETE /api/services/{id}/databases/{dbId}
func (h *ClientHandler) DeleteDatabase(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r, "id")
	if !ok {
		return
	}
	dbID, ok := idParam(w, r, "dbId")
	if !ok {
		return
	}
	if err := h.Service.DeleteDatabase(r.Context(), middleware.CurrentUser(r).ID, id, dbID); err != nil {
		clientError(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

// POST /api/services/{id}/power  body: {"action": "start"|"stop"|"restart"}
func (h *ClientHandler) Power(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r, "id")
	if !ok {
		return
	}
	var req struct {
		Action string `json:"action"`
	}
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, "INVALID_JSON", "Format request tidak valid")
		return
	}
	// Start/stop/restart sungguhan bisa > WriteTimeout global (15 detik).
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(60 * time.Second))
	state, err := h.Service.Power(r.Context(), middleware.CurrentUser(r).ID, id, req.Action)
	if err != nil {
		clientError(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]string{"power_state": state})
}

// GET /api/services/{id}/vps/root-password
func (h *ClientHandler) RootPassword(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r, "id")
	if !ok {
		return
	}
	pw, err := h.Service.RootPassword(r.Context(), middleware.CurrentUser(r).ID, id)
	if err != nil {
		clientError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.JSON(w, http.StatusOK, map[string]string{"username": "root", "root_password": pw})
}

func idParam(w http.ResponseWriter, r *http.Request, name string) (uint64, bool) {
	id, err := strconv.ParseUint(chi.URLParam(r, name), 10, 64)
	if err != nil || id == 0 {
		httpx.Error(w, http.StatusNotFound, "NOT_FOUND", "Data tidak ditemukan")
		return 0, false
	}
	return id, true
}

func clientError(w http.ResponseWriter, err error) {
	type m struct {
		status int
		code   string
	}
	known := map[error]m{
		client.ErrNotFound:          {http.StatusNotFound, "NOT_FOUND"},
		client.ErrNotHosting:        {http.StatusConflict, "NOT_SHARED_HOSTING"},
		client.ErrNotVPS:            {http.StatusConflict, "NOT_VPS"},
		client.ErrNotActive:         {http.StatusConflict, "SERVICE_NOT_ACTIVE"},
		client.ErrDBLimit:           {http.StatusConflict, "DATABASE_LIMIT_REACHED"},
		client.ErrDBExists:          {http.StatusConflict, "DATABASE_EXISTS"},
		client.ErrBadName:           {http.StatusUnprocessableEntity, "VALIDATION_ERROR"},
		client.ErrBadAction:         {http.StatusUnprocessableEntity, "VALIDATION_ERROR"},
		client.ErrVPSNotProvisioned: {http.StatusConflict, "VPS_NOT_READY"},
		client.ErrAgentFailed:       {http.StatusBadGateway, "AGENT_FAILED"},
		client.ErrDBNotConfigured:   {http.StatusServiceUnavailable, "FEATURE_NOT_CONFIGURED"},
	}
	for e, v := range known {
		if errors.Is(err, e) {
			msg := err.Error()
			if e == client.ErrBadName {
				msg = "Nama database 1-16 karakter: huruf kecil dan angka"
			} else if e == client.ErrBadAction {
				msg = "Aksi harus start, stop, atau restart"
			} else {
				msg = upperFirst(e.Error())
			}
			httpx.Error(w, v.status, v.code, msg)
			return
		}
	}
	log.Printf("client: %v", err)
	httpx.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Terjadi kesalahan server")
}

func upperFirst(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return s
	}
	r[0] = unicode.ToUpper(r[0])
	return string(r)
}
