package handler

import (
	"context"
	"log"
	"net/http"
	"time"

	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/agent"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/httpx"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/product"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/repository"
)

type ProductHandler struct {
	Repo   *repository.ProductRepository
	Agents agent.Provider
}

// List: GET /api/products — katalog publik untuk FE-Billing.
func (h *ProductHandler) List(w http.ResponseWriter, r *http.Request) {
	rows, err := h.Repo.ListActive(r.Context())
	if err != nil {
		log.Printf("list products: %v", err)
		httpx.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Gagal mengambil daftar produk")
		return
	}
	capacityByServer := map[uint]*agent.CapacitySnapshot{}
	seen := map[uint]bool{}
	for _, row := range rows {
		if row.Type != "vps" || row.MaxSlots <= row.UsedSlots || seen[row.ServerID] {
			continue
		}
		seen[row.ServerID] = true
		if h.Agents == nil {
			continue
		}
		ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
		cl, agentErr := h.Agents.ForServer(ctx, row.ServerID)
		if agentErr == nil {
			var result agent.Result
			result, agentErr = cl.Exec(ctx, agent.Request{Action: agent.ActionReadCapacity})
			if agentErr == nil {
				capacityByServer[row.ServerID] = result.Capacity
			}
		}
		cancel()
		if agentErr != nil {
			log.Printf("kapasitas VPS server %d tidak dapat diperiksa: %v", row.ServerID, agentErr)
		}
	}
	out := make([]product.Product, 0, len(rows))
	for _, row := range rows {
		out = append(out, product.FromRow(row, capacityByServer[row.ServerID]))
	}
	httpx.JSON(w, http.StatusOK, out)
}
