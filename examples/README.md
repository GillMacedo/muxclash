# Examples

- `shop/`: a made-up service with four mistakes muxclash reports. Its tests (`cd examples/shop && go test ./...`) show each one with net/http: three startup panics, each behind a setting that is off by default, and a `DELETE` route whose handler reads `r.PathValue("id")` from a route named `{orderID}`. `go run ./cmd/shop -check` starts; `SHOP_MCP=1 go run ./cmd/shop -check` panics. The pprof conflict needs Go 1.23 or newer, when net/http/pprof started registering `GET /debug/pprof/`.
- `healthy/`: the same patterns written so every feature can be on at once. muxclash must stay quiet, and its test serves every route with all features on.
- `legacy/`: a module whose go.mod says `go 1.21` and registers `POST /webhook`. Its test shows the route returns 404.
- `testdata/cut/`: the first 1200 bytes of `healthy/main.go`, to show exit 3 on a file cut off partway. Go tools ignore `testdata`.

Each example has its own go.mod, so the root module's `go test ./...` doesn't build them. All of them use only the standard library.
