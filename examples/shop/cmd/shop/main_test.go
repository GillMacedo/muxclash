package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// register runs newMux and returns its panic message, if any.
func register(c config) (mux *http.ServeMux, msg string) {
	defer func() {
		if r := recover(); r != nil {
			msg = fmt.Sprint(r)
		}
	}()
	return newMux(c), ""
}

func TestDefaultConfigStarts(t *testing.T) {
	if _, msg := register(config{}); msg != "" {
		t.Fatalf("default config panicked: %s", msg)
	}
}

// Each optional feature panics at startup, as muxclash reports.
func TestFeaturesPanic(t *testing.T) {
	cases := []struct {
		name string
		c    config
		want string
	}{
		{"hub", config{hub: true}, `pattern "GET /api/streaming/{stream...}"`},
		{"mcp", config{mcp: true}, `pattern "/mcp"`},
	}
	// net/http/pprof registers "GET /debug/pprof/" from Go 1.23 on. Before
	// that it registers "/debug/pprof/", and heap-delta doesn't conflict.
	if goMinor() >= 23 {
		cases = append(cases, struct {
			name string
			c    config
			want string
		}{"debug", config{debug: true}, `pattern "/debug/pprof/heap-delta"`})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, msg := register(tc.c)
			if !strings.Contains(msg, tc.want) || !strings.Contains(msg, "conflicts with") {
				t.Fatalf("got panic %q, want one about %s", msg, tc.want)
			}
			t.Log(msg)
		})
	}
}

// DELETE /orders/{orderID} reads r.PathValue("id"), which is always empty.
func TestDeleteOrderLosesID(t *testing.T) {
	mux, _ := register(config{})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	for method, want := range map[string]string{"GET": "order 42\n", "DELETE": "deleted \n"} {
		req, _ := http.NewRequest(method, srv.URL+"/orders/42", nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if string(body) != want {
			t.Errorf("%s /orders/42 = %q, want %q", method, body, want)
		}
	}
}

func goMinor() int {
	parts := strings.Split(strings.TrimPrefix(runtime.Version(), "go"), ".")
	if len(parts) < 2 {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimRightFunc(parts[1], func(r rune) bool { return r < '0' || r > '9' }))
	return n
}
