// Package httpx berisi helper format respons JSON yang seragam:
//
//	{"success": bool, "data": ..., "error": {"code": "...", "message": "..."}}
package httpx

import (
	"encoding/json"
	"log"
	"net/http"
)

type ErrorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	// Fields (opsional): pesan error per field untuk form, mis. {"email": "..."}.
	Fields map[string]string `json:"fields,omitempty"`
}

type Response struct {
	Success bool       `json:"success"`
	Data    any        `json:"data"`
	Error   *ErrorBody `json:"error"`
}

// JSON menulis respons sukses.
func JSON(w http.ResponseWriter, status int, data any) {
	write(w, status, Response{Success: true, Data: data})
}

// Error menulis respons gagal. code dipakai frontend untuk logika
// (mis. "VALIDATION_ERROR"), message untuk ditampilkan ke user.
func Error(w http.ResponseWriter, status int, code, message string) {
	write(w, status, Response{Success: false, Error: &ErrorBody{Code: code, Message: message}})
}

// ValidationError: 422 dengan daftar error per field.
func ValidationError(w http.ResponseWriter, fields map[string]string) {
	write(w, http.StatusUnprocessableEntity, Response{Success: false, Error: &ErrorBody{
		Code: "VALIDATION_ERROR", Message: "Periksa kembali data yang diisi", Fields: fields,
	}})
}

func write(w http.ResponseWriter, status int, body Response) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		log.Printf("gagal encode respons: %v", err)
	}
}
