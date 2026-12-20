package handler

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/admin"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/agent"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/capacity"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/httpx"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/middleware"
)

// AdminHandler: endpoint dashboard admin. Semua route ini berada di balik
// middleware Authenticate + RequireRole("admin").
type AdminHandler struct {
	Service *admin.Service
	Agents  agent.Provider
}

// GET /api/admin/overview
func (h *AdminHandler) Overview(w http.ResponseWriter, r *http.Request) {
	out, err := h.Service.Overview(r.Context())
	if err != nil {
		adminError(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, out)
}

// GET /api/admin/users?role=client&status=active&q=budi&page=1&per_page=20
func (h *AdminHandler) ListUsers(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := admin.UserFilter{Role: q.Get("role"), Status: q.Get("status"), Query: q.Get("q")}
	if !oneOf(f.Role, "", "admin", "client") || !oneOf(f.Status, "", "active", "suspended") {
		httpx.Error(w, http.StatusUnprocessableEntity, "VALIDATION_ERROR", "Filter role/status tidak dikenal")
		return
	}
	if len(f.Query) > 100 {
		f.Query = f.Query[:100]
	}
	out, err := h.Service.ListUsers(r.Context(), f, pageParam(r))
	if err != nil {
		adminError(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, out)
}

// GET /api/admin/users/{id}/services
func (h *AdminHandler) ListClientServices(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r, "id")
	if !ok {
		return
	}
	rows, err := h.Service.ListClientServices(r.Context(), id)
	if err != nil {
		adminError(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, rows)
}

// PATCH /api/admin/users/{id}/status  body: {"status": "active"|"suspended"}
func (h *AdminHandler) SetUserStatus(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r, "id")
	if !ok {
		return
	}
	var req struct {
		Status string `json:"status"`
	}
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, "INVALID_JSON", "Format request tidak valid")
		return
	}
	out, err := h.Service.SetUserStatus(r.Context(), middleware.CurrentUser(r).ID, id, req.Status)
	if err != nil {
		adminError(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, out)
}

// POST /api/admin/services/{id}/terminate
func (h *AdminHandler) TerminateService(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r, "id")
	if !ok {
		return
	}
	status, err := h.Service.RequestTermination(r.Context(), id)
	if err != nil {
		adminError(w, err)
		return
	}
	httpx.JSON(w, http.StatusAccepted, map[string]any{"service_id": id, "status": status})
}

// POST /api/admin/services/{id}/provisioning-retry
func (h *AdminHandler) RetryProvisioning(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r, "id")
	if !ok {
		return
	}
	if err := h.Service.RequestProvisioningRetry(r.Context(), middleware.CurrentUser(r).ID, id); err != nil {
		adminError(w, err)
		return
	}
	httpx.JSON(w, http.StatusAccepted, map[string]any{"service_id": id, "status": "retry_queued"})
}

// GET /api/admin/servers
func (h *AdminHandler) ListServers(w http.ResponseWriter, r *http.Request) {
	out, err := h.Service.ListServers(r.Context())
	if err != nil {
		adminError(w, err)
		return
	}
	for i := range out {
		out[i].CapacityStatus = "unknown"
		if h.Agents == nil {
			continue
		}
		ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
		cl, agentErr := h.Agents.ForServer(ctx, out[i].ID)
		if agentErr == nil {
			var result agent.Result
			result, agentErr = cl.Exec(ctx, agent.Request{Action: agent.ActionReadCapacity})
			if agentErr == nil && result.Capacity != nil {
				age := time.Since(result.Capacity.MeasuredAt)
				if !result.Capacity.MeasuredAt.IsZero() && age >= 0 && age <= capacity.MaxMeasurementAge {
					out[i].Capacity = result.Capacity
					out[i].CapacityStatus = "measured"
				}
			}
		}
		cancel()
		if agentErr != nil {
			log.Printf("kapasitas server %d tidak dapat diperiksa: %v", out[i].ID, agentErr)
		}
	}
	httpx.JSON(w, http.StatusOK, out)
}

// GET /api/admin/products
func (h *AdminHandler) ListProducts(w http.ResponseWriter, r *http.Request) {
	out, err := h.Service.ListProducts(r.Context())
	if err != nil {
		adminError(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, out)
}

// PUT /api/admin/products/{id}  body: field yang mau diubah saja,
// mis. {"price_monthly": 50000, "is_active": false}
func (h *AdminHandler) UpdateProduct(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r, "id")
	if !ok {
		return
	}
	var req admin.ProductUpdate
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, "INVALID_JSON", "Format request tidak valid")
		return
	}
	if errs := req.Validate(); len(errs) > 0 {
		httpx.ValidationError(w, errs)
		return
	}
	out, err := h.Service.UpdateProduct(r.Context(), id, req)
	if err != nil {
		adminError(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, out)
}

// GET /api/admin/invoices?status=unpaid&page=1
func (h *AdminHandler) ListInvoices(w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	if !oneOf(status, "", "unpaid", "paid", "overdue", "cancelled") {
		httpx.Error(w, http.StatusUnprocessableEntity, "VALIDATION_ERROR", "Filter status tidak dikenal")
		return
	}
	out, err := h.Service.ListInvoices(r.Context(), status, pageParam(r))
	if err != nil {
		adminError(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, out)
}

// GET /api/admin/logs?type=provisioning|webhook&failed=1&service_id=2&page=1
func (h *AdminHandler) Logs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	failed := q.Get("failed") == "1" || q.Get("failed") == "true"
	switch q.Get("type") {
	case "", "provisioning":
		var serviceID uint64
		if v := q.Get("service_id"); v != "" {
			n, err := strconv.ParseUint(v, 10, 64)
			if err != nil {
				httpx.Error(w, http.StatusUnprocessableEntity, "VALIDATION_ERROR", "service_id harus angka")
				return
			}
			serviceID = n
		}
		out, err := h.Service.ProvisioningLogs(r.Context(), serviceID, failed, pageParam(r))
		if err != nil {
			adminError(w, err)
			return
		}
		httpx.JSON(w, http.StatusOK, out)
	case "webhook":
		out, err := h.Service.WebhookLogs(r.Context(), failed, pageParam(r))
		if err != nil {
			adminError(w, err)
			return
		}
		httpx.JSON(w, http.StatusOK, out)
	default:
		httpx.Error(w, http.StatusUnprocessableEntity, "VALIDATION_ERROR", "type harus provisioning atau webhook")
	}
}

func pageParam(r *http.Request) admin.Page {
	q := r.URL.Query()
	p, _ := strconv.Atoi(q.Get("page"))
	pp, _ := strconv.Atoi(q.Get("per_page"))
	return admin.Page{Page: p, PerPage: pp}.Normalize()
}

func oneOf(v string, allowed ...string) bool {
	for _, a := range allowed {
		if v == a {
			return true
		}
	}
	return false
}

func adminError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, admin.ErrNotFound):
		httpx.Error(w, http.StatusNotFound, "NOT_FOUND", "Data tidak ditemukan")
	case errors.Is(err, admin.ErrSelf):
		httpx.Error(w, http.StatusConflict, "CANNOT_SUSPEND_SELF", upperFirst(err.Error()))
	case errors.Is(err, admin.ErrTargetAdmin):
		httpx.Error(w, http.StatusConflict, "CANNOT_SUSPEND_ADMIN", upperFirst(err.Error()))
	case errors.Is(err, admin.ErrBadStatus):
		httpx.ValidationError(w, map[string]string{"status": "Harus active atau suspended"})
	case errors.Is(err, admin.ErrNothingToSet):
		httpx.Error(w, http.StatusUnprocessableEntity, "VALIDATION_ERROR", "Tidak ada field yang diubah")
	case errors.Is(err, admin.ErrServiceState):
		httpx.Error(w, http.StatusConflict, "SERVICE_STATE_CONFLICT", "Layanan tidak berada pada status yang dapat diakhiri")
	case errors.Is(err, admin.ErrRetryState):
		httpx.Error(w, http.StatusConflict, "PROVISIONING_RETRY_NOT_ALLOWED", "Retry hanya dapat diminta untuk layanan berbayar yang masih provisioning dan percobaan terakhirnya gagal")
	case errors.Is(err, admin.ErrRetryQueued):
		httpx.Error(w, http.StatusConflict, "PROVISIONING_RETRY_QUEUED", "Retry untuk layanan ini sudah masuk antrean")
	default:
		log.Printf("admin: %v", err)
		httpx.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Terjadi kesalahan server")
	}
}
