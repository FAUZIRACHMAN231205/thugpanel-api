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

func write(w http.ResponseWriter, status int, body Response) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		log.Printf("gagal encode respons: %v", err)
	}
}
