// cmd/genkey: mencetak string acak untuk JWT_SECRET.
//
//	go run ./cmd/genkey
package main

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
)

func main() {
	b := make([]byte, 48)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	fmt.Println(base64.RawURLEncoding.EncodeToString(b))
}
