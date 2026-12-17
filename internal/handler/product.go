package handler

import (
	"log"
	"net/http"

	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/httpx"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/product"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/repository"
)

type ProductHandler struct {
	Repo *repository.ProductRepository
}

// List: GET /api/products — katalog publik untuk FE-Billing.
func (h *ProductHandler) List(w http.ResponseWriter, r *http.Request) {
	rows, err := h.Repo.ListActive(r.Context())
	if err != nil {
		log.Printf("list products: %v", err)
		httpx.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Gagal mengambil daftar produk")
		return
	}
	out := make([]product.Product, 0, len(rows))
	for _, row := range rows {
		out = append(out, product.FromRow(row))
	}
	httpx.JSON(w, http.StatusOK, out)
}
