// Command folio serves self-hosted artifacts for AI agents.
package main

import (
	"log"
	"net/http"
	"os"
)

func main() {
	addr := os.Getenv("FOLIO_PRIVATE_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	})
	log.Printf("folio listening on %s", addr)
	log.Fatal(http.ListenAndServe(addr, mux))
}
