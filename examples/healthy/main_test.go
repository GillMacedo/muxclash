package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Every feature on at once starts, and each route answers.
func TestAllFeaturesStart(t *testing.T) {
	s := newServer(config{hub: true, mcp: true, debug: true})
	srv := httptest.NewServer(s.mux)
	defer srv.Close()
	for path, want := range map[string]string{
		"/":                  "home\n",
		"/orders/7":          "order 7\n",
		"/files/":            "all files\n",
		"/files/a.txt":       "file a.txt\n",
		"/api/streaming/":    "streams\n",
		"/api/streaming/a/b": "a/b\n",
		"/mcp":               "mcp\n",
		"/status":            "ok\n",
	} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if string(body) != want {
			t.Errorf("GET %s = %q, want %q", path, body, want)
		}
	}
}
