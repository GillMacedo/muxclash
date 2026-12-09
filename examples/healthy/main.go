// Command healthy uses the same ServeMux patterns as examples/shop,
// written so that every feature can be turned on together. muxclash must
// report nothing here.
package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	_ "net/http/pprof"
	"os"
)

type config struct {
	hub, mcp, debug bool
}

type server struct {
	mux *http.ServeMux
}

func main() {
	check := flag.Bool("check", false, "register the routes and exit")
	flag.Parse()
	on := os.Getenv("ALL") != ""
	s := newServer(config{hub: on, mcp: on, debug: on})
	if *check {
		fmt.Println("routes registered")
		return
	}
	log.Fatal(http.ListenAndServe(":8080", s.mux))
}

func newServer(c config) *server {
	s := &server{mux: http.NewServeMux()}
	s.routes()
	if c.mcp {
		s.mux.HandleFunc("GET /mcp", mcp)
		s.mux.HandleFunc("POST /mcp", mcp)
	}
	if c.hub {
		s.mux.HandleFunc("GET /api/streaming/{$}", streamIndex)
		s.mux.HandleFunc("GET /api/streaming/{stream...}", stream)
	}
	if c.debug {
		http.HandleFunc("GET /debug/pprof/heap-delta", heapDelta)
	}
	// The same pattern on two branches is fine: only one runs.
	if os.Getenv("MAINTENANCE") != "" {
		s.mux.HandleFunc("/status", maintenance)
	} else {
		s.mux.HandleFunc("/status", status)
	}
	return s
}

func (s *server) routes() {
	handle := func(pattern string, h http.HandlerFunc) {
		s.mux.Handle(pattern, logged(h))
	}
	handle("GET /{$}", home)
	handle("GET /orders/{orderID}", s.getOrder)
	handle("DELETE /orders/{orderID}", s.deleteOrder)
	// One handler on two routes may check for a missing wildcard.
	handle("GET /files/", files)
	handle("GET /files/{name}", files)
}

func logged(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { h(w, r) }
}

func home(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, "home") }

func (s *server) getOrder(w http.ResponseWriter, r *http.Request) {
	fmt.Fprintln(w, "order", r.PathValue("orderID"))
}

func (s *server) deleteOrder(w http.ResponseWriter, r *http.Request) {
	fmt.Fprintln(w, "deleted", r.PathValue("orderID"))
}

func files(w http.ResponseWriter, r *http.Request) {
	if name := r.PathValue("name"); name != "" {
		fmt.Fprintln(w, "file", name)
		return
	}
	fmt.Fprintln(w, "all files")
}

func mcp(w http.ResponseWriter, r *http.Request)         { fmt.Fprintln(w, "mcp") }
func streamIndex(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, "streams") }
func stream(w http.ResponseWriter, r *http.Request)      { fmt.Fprintln(w, r.PathValue("stream")) }
func heapDelta(w http.ResponseWriter, r *http.Request)   { fmt.Fprintln(w, "delta") }
func status(w http.ResponseWriter, r *http.Request)      { fmt.Fprintln(w, "ok") }
func maintenance(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, "maintenance") }
