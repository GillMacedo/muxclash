// Package api holds the shop's HTTP handlers.
package api

import (
	"fmt"
	"net/http"
)

// Register adds the API routes. The MCP endpoint is optional.
func Register(mux *http.ServeMux, withMCP bool) {
	handle := func(pattern string, h http.HandlerFunc) {
		mux.Handle(pattern, logged(h))
	}
	handle("GET /", home)
	handle("GET /orders/{orderID}", getOrder)
	handle("DELETE /orders/{orderID}", deleteOrder)
	if withMCP {
		mountMCP(mux)
	}
}

func mountMCP(mux *http.ServeMux) {
	mux.HandleFunc("/mcp", mcp)
}

func logged(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h(w, r)
	}
}

func home(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, "shop") }

func getOrder(w http.ResponseWriter, r *http.Request) {
	fmt.Fprintln(w, "order", r.PathValue("orderID"))
}

func deleteOrder(w http.ResponseWriter, r *http.Request) {
	fmt.Fprintln(w, "deleted", r.PathValue("id"))
}

func mcp(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, "mcp") }

// StreamIndex lists the streams.
func StreamIndex(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, "streams") }

// Stream serves one stream.
func Stream(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, "stream", r.PathValue("stream")) }

// HeapDelta serves a heap profile diff.
func HeapDelta(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, "delta") }
