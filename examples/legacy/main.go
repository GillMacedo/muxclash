// Command legacy uses a Go 1.22 ServeMux pattern in a module whose go.mod
// still says go 1.21. Go then keeps the old mux for this binary, so
// "POST /webhook" is matched as a literal path that no request has.
package main

import (
	"fmt"
	"log"
	"net/http"
)

func newMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /webhook", webhook)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, "ok") })
	return mux
}

func webhook(w http.ResponseWriter, r *http.Request) {
	fmt.Fprintln(w, "received")
}

func main() {
	log.Fatal(http.ListenAndServe(":8080", newMux()))
}
