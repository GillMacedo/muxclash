---
name: checking-servemux-routes
description: Finds Go net/http ServeMux routes that panic at startup or never match. Use when the user asks why a Go service panics with "pattern ... conflicts with pattern ...", "matches more methods than", "matches the same requests as", "http: multiple registrations for" or "http: nil handler"; why a Go 1.22 style route such as "GET /items/{id}" returns 404; why r.PathValue returns an empty string; or wants a review of Go code or a pull request that adds http.Handle, http.HandleFunc, ServeMux.Handle or ServeMux.HandleFunc routes, an MCP or debug endpoint, or an import of net/http/pprof.
---

# Checking ServeMux routes in Go code

Since Go 1.22, `http.ServeMux` panics when a new pattern conflicts with one already on the mux, such as `/mcp` next to `GET /`, or `GET /a/` next to `GET /a/{rest...}`. The panic happens when the route is registered, so a route added only when a flag is set, or only when Redis is reachable, crashes production while tests of the default setup pass. Packages register on `http.DefaultServeMux` in `init`: `net/http/pprof` adds `GET /debug/pprof/` from Go 1.23 on, so a debug route like `/debug/pprof/extra` with no method panics. A module whose go.mod says `go 1.21` or lower keeps the old mux, which treats `POST /hook` and `{id}` as literal text. And `r.PathValue("id")` returns `""` when the route's wildcard is named `{orderID}`.

## Run the tool

From the module directory, or with directories as arguments:

    sh "${CLAUDE_PLUGIN_ROOT}/scripts/run.sh" path/to/module

It runs `go list` (never downloading anything) and type-checks the module and its dependencies from source. It doesn't build or run the code. If dependencies are missing, it says so: run `go mod download` and try again only if the user agrees. Add `-json` for structured output. Test files aren't read.

Exit codes: 0 done, 1 with `-fail` when there are findings, 2 bad usage, 3 the input can't be trusted. With exit 3, show the user the reason (a file that doesn't parse or type-check, a cut-off go.mod, missing modules, a Go version the local toolchain can't build, no net/http use, no route registrations) and stop. Never report a clean result from an exit 3 run.

## Read the result

- `CONFLICT` (panic): two patterns on the same mux that net/http refuses to hold together. The message is net/http's own explanation. The "runs from" lines list the calls and conditions on the way to each registration: a finding under `if withMCP` panics only when that is true.
- `INVALID` (panic): a pattern net/http can't parse, or a nil handler.
- `LEGACY` (never matches): the binary uses the Go 1.21 mux (go line below 1.22, or `httpmuxgo121=1` in a godebug setting) and the pattern has a method or a wildcard.
- `PATHVALUE` (always ""): a handler reads a wildcard that none of its registered patterns has.
- `NOTE` lines say what wasn't checked: patterns built at run time, routes added through an interface or a function muxclash can't see into.

## Then

1. For each CONFLICT, open both lines and say which setting turns on the second registration. If one side is in a dependency's `init`, name the import that brings it in.
2. Suggest a fix that keeps both routes working: add a method (`GET /mcp`, `POST /mcp`), use `{$}` for an exact match (`GET /api/streaming/{$}`), drop the duplicate, or move debug routes to their own mux.
3. To confirm, write a test that builds the mux with that setting on and recovers the panic, or run the binary with it.
4. For LEGACY, the fix is raising the go line to 1.22 or later, after checking the other GODEBUG changes that brings.

## Don't

- Don't edit the code unless the user asks.
- Don't say routes are safe because muxclash found nothing. It checks only patterns it can read as constants and muxes it can follow; the NOTE lines count what it skipped. Routers like chi, gorilla/mux, gin and echo aren't checked.
