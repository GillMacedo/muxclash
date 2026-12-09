// Command shop is a made-up service with ServeMux mistakes that compile,
// pass a test of the default setup, and panic at startup when an optional
// feature is turned on.
package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	_ "net/http/pprof"
	"os"

	"example.com/shop/internal/api"
)

type config struct {
	hub   bool // live order streams, on in production
	mcp   bool // MCP endpoint for agents
	debug bool // profiling server on localhost:6060
}

func main() {
	check := flag.Bool("check", false, "register the routes and exit")
	flag.Parse()
	c := config{
		hub:   os.Getenv("SHOP_HUB") != "",
		mcp:   os.Getenv("SHOP_MCP") != "",
		debug: os.Getenv("SHOP_DEBUG") != "",
	}
	mux := newMux(c)
	if *check {
		fmt.Println("routes registered")
		return
	}
	log.Fatal(http.ListenAndServe(":8080", mux))
}

func newMux(c config) *http.ServeMux {
	mux := http.NewServeMux()
	api.Register(mux, c.mcp)

	if c.hub {
		mux.HandleFunc("GET /api/streaming/", api.StreamIndex)
		mux.HandleFunc("GET /api/streaming/{stream...}", api.Stream)
	}

	// The debug server uses the default mux, where net/http/pprof
	// registers its handlers in an init function.
	if c.debug {
		http.HandleFunc("/debug/pprof/heap-delta", api.HeapDelta)
		go func() { log.Fatal(http.ListenAndServe("localhost:6060", nil)) }()
	}
	return mux
}
