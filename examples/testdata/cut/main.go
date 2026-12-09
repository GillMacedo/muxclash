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
		s.mux.HandleFunc("/status", s