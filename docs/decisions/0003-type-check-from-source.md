# 3. Type-check from source with go list

Status: accepted, 2026-12-09

Finding which mux a call goes to, and which function a handler is, needs types. muxclash runs `go list -deps` and type-checks every package with `go/types`, standard library only, so the plugin builds with no go.mod and no downloads. It needs the module's dependencies in the module cache and never fetches them (`GOPROXY=off`). Packages that can't reach net/http are checked without function bodies, since they can't register a route.
