package agentd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"time"

	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/agent"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/httpx"
)

// Server: HTTP handler daemon agent.
//
//	GET  /health   tanpa auth (hanya "ok", tidak membocorkan apa pun)
//	POST /v1/exec  wajib tanda tangan HMAC (lihat agent.Verifier)
type Server struct {
	Verifier *agent.Verifier
	Exec     *Executor
	Timeout  time.Duration // batas waktu satu aksi, default 15 menit
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		httpx.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("POST "+agent.ExecPath, s.exec)
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		httpx.Error(w, http.StatusNotFound, "NOT_FOUND", "Endpoint tidak ditemukan")
	})
	return mux
}

func (s *Server) exec(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		httpx.Error(w, http.StatusRequestEntityTooLarge, "BODY_TOO_LARGE", "Body terlalu besar")
		return
	}
	if err := s.Verifier.Verify(r.Method, r.URL.Path, r.Header.Get(agent.HeaderTimestamp),
		r.Header.Get(agent.HeaderNonce), r.Header.Get(agent.HeaderSignature), body); err != nil {
		log.Printf("tolak request dari %s: %v", httpx.ClientIP(r), err)
		httpx.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "Tanda tangan tidak valid")
		return
	}

	var req agent.Request
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		httpx.Error(w, http.StatusBadRequest, "INVALID_JSON", "Format request tidak valid")
		return
	}
	if err := req.Validate(); err != nil {
		httpx.Error(w, http.StatusUnprocessableEntity, "VALIDATION_ERROR", err.Error())
		return
	}

	timeout := s.Timeout
	if timeout == 0 {
		timeout = 15 * time.Minute
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()

	start := time.Now()
	res, err := s.Exec.Do(ctx, req)
	target := req.VMName + req.Username
	if err != nil {
		log.Printf("%s %s GAGAL (%s): %v", req.Action, target, time.Since(start).Round(time.Millisecond), err)
		code := "EXEC_FAILED"
		if errors.Is(err, context.DeadlineExceeded) {
			code = "TIMEOUT"
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(httpx.Response{Success: false, Data: res,
			Error: &httpx.ErrorBody{Code: code, Message: err.Error()}})
		return
	}
	log.Printf("%s %s ok (%s)", req.Action, target, time.Since(start).Round(time.Millisecond))
	httpx.JSON(w, http.StatusOK, res)
}
