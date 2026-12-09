# muxclash: find Go ServeMux routes that panic at startup

[![CI](https://github.com/GillMacedo/muxclash/actions/workflows/ci.yml/badge.svg)](https://github.com/GillMacedo/muxclash/actions/workflows/ci.yml) [![MIT license](https://img.shields.io/badge/license-MIT-blue)](LICENSE)

**A Claude Code skill and Go CLI for Go services that use `net/http` routing. It reads the module's source and reports `http.ServeMux` patterns that panic at startup with "pattern ... conflicts with pattern ...", including routes registered only behind a flag and routes a dependency adds in `init`, plus Go 1.22 patterns that the old mux treats as literal text and `r.PathValue` names the route doesn't have.**

Since Go 1.22, `ServeMux` panics when you register a pattern that conflicts with one already on the mux: `/mcp` next to `GET /`, `GET /a/` next to `GET /a/{rest...}`, or a debug route next to what `net/http/pprof` registers. The panic happens at registration, so a route added only when a feature is on passes every test of the default setup and crashes the service when the feature is turned on in production. Recent reports include gotodon issue 144 (streaming routes added only when Redis is reachable), gghstats issue 197 (`serve --mcp` with the HTML dashboard) and Grafana Agent issue 6972 (pyroscope's `godeltaprof` next to `net/http/pprof` in Go 1.23).

`muxclash` runs `go list`, type-checks the module and its dependencies from source, and finds every route registration in code that can run, with the `if`, `switch` and calls that lead to it. It follows the mux through variables, struct fields, helper functions and closures, and the pattern through constants and string parameters. Then it registers each pair of patterns on a real `http.ServeMux` and reports what net/http says. It never builds or runs your code, never downloads anything, and refuses to give a result when it can't read the input.

## What you can ask Claude

- "Our service panics at startup with `pattern "/mcp" conflicts with pattern "GET /"`. Which registrations clash?"
- "Will turning on the debug server panic now that we're on Go 1.23?"
- "Review this PR that adds routes to our ServeMux."
- "Why does `r.PathValue("id")` return an empty string?"
- "Why does `POST /webhook` return 404?"

## Install

As a Claude Code plugin:

    claude plugin marketplace add GillMacedo/muxclash
    claude plugin install muxclash@muxclash-marketplace

Or as a CLI with Go 1.22 or newer. It has no dependencies:

    go run github.com/GillMacedo/muxclash/plugin/scripts@v0.1.0 path/to/module

From a clone, use `go run ./plugin/scripts`, or `sh plugin/scripts/run.sh` from any folder. The module you check needs its dependencies in the module cache (`go mod download`).

## Example

`examples/shop` is a made-up service. Each of its three optional features (live streams, an MCP endpoint, a debug server) panics at startup when turned on, and its `DELETE /orders/{orderID}` handler reads `r.PathValue("id")`. Its own tests (`go test ./...` in that folder) show all four with net/http, and the binary starts fine with the defaults. The pprof conflict needs Go 1.23 or newer.

    $ go run ./plugin/scripts examples/shop
    muxclash: 2 packages in the module, 1 main package. Found 12 route registrations
    on 2 muxes; checked 12. 4 problems.

    CONFLICT  examples/shop/cmd/shop/main.go:45  "GET /api/streaming/{stream...}"
      Conflicts with "GET /api/streaming/" at examples/shop/cmd/shop/main.go:44, on
      variable mux (examples/shop/cmd/shop/main.go:31). net/http panics when the
      second of the two is registered: GET /api/streaming/{stream...} matches the
      same requests as GET /api/streaming/.
      This one runs from main(), via newMux() (examples/shop/cmd/shop/main.go:31),
      if c.hub (examples/shop/cmd/shop/main.go:43).
      The other runs from main(), via newMux() (examples/shop/cmd/shop/main.go:31),
      if c.hub (examples/shop/cmd/shop/main.go:43).

    CONFLICT  examples/shop/cmd/shop/main.go:51  "/debug/pprof/heap-delta"
      Conflicts with "GET /debug/pprof/" from init() in net/http/pprof, on
      http.DefaultServeMux. net/http panics when the second of the two is
      registered: /debug/pprof/heap-delta matches more methods than GET
      /debug/pprof/, but has a more specific path pattern.
      This one runs from main(), via newMux() (examples/shop/cmd/shop/main.go:31),
      if c.debug (examples/shop/cmd/shop/main.go:50).

    CONFLICT  examples/shop/internal/api/api.go:23  "/mcp"
      Conflicts with "GET /" at examples/shop/internal/api/api.go:12, on variable
      mux (examples/shop/cmd/shop/main.go:31). net/http panics when the second of
      the two is registered: /mcp matches more methods than GET /, but has a more
      specific path pattern.
      This one runs from main(), via newMux() (examples/shop/cmd/shop/main.go:31),
      via Register() (examples/shop/cmd/shop/main.go:41), if withMCP
      (examples/shop/internal/api/api.go:17), via mountMCP()
      (examples/shop/internal/api/api.go:18).
      The other runs from main(), via newMux() (examples/shop/cmd/shop/main.go:31),
      via Register() (examples/shop/cmd/shop/main.go:41), via handle()
      (examples/shop/internal/api/api.go:14).

    PATHVALUE  examples/shop/internal/api/api.go:39  "DELETE /orders/{orderID}"
      r.PathValue("id") reads a wildcard that no pattern for this handler has, so it
      always returns "". The handler is registered with "DELETE /orders/{orderID}".
      Wildcards there: orderID.

### Healthy code stays quiet

`examples/healthy` registers the same kinds of routes correctly: methods on `/mcp`, `{$}` for the stream index, a method on the pprof route, the same pattern in two branches of one `if`, and one handler on `GET /files/` and `GET /files/{name}`. Its test turns every feature on and requests every route. `go run` turns every failing exit code into 1, so these use `run.sh` to show the real one:

    $ sh plugin/scripts/run.sh -fail examples/healthy; echo "exit $?"
    muxclash: 1 package in the module, 1 main package. Found 17 route registrations
    on 2 muxes; checked 17. No problems found.
    exit 0

### The old mux

`examples/legacy` says `go 1.21` in go.mod, so Go keeps the old mux for the binary and `POST /webhook` is a literal path. Its test gets a 404:

    $ go run ./plugin/scripts examples/legacy
    muxclash: 1 package in the module, 1 main package. Found 2 route registrations
    on 1 mux; checked 2. 1 problem.

    LEGACY  examples/legacy/main.go:14  "POST /webhook"
      This binary uses the Go 1.21 ServeMux (GODEBUG httpmuxgo121=1, set by a go
      line below 1.22 or a godebug setting), which treats the method and {wildcards}
      as literal text, so requests never reach this handler and r.PathValue returns
      "".
      It runs from main(), via newMux() (examples/legacy/main.go:24).

### Input it can't trust

A Go file cut off partway gives no result and exit 3, with or without `-fail`:

    $ sh plugin/scripts/run.sh -fail examples/testdata/cut; echo "exit $?"
    muxclash: can't check "examples/testdata/cut". No result:
      examples/testdata/cut/main.go: doesn't end with a newline, so it may have been cut off (gofmt always writes one)
      examples/testdata/cut/main.go: doesn't parse as Go: examples/testdata/cut/main.go:53:32: missing ',' before newline in argument list
      package example.com/healthy doesn't type-check: examples/testdata/cut/main.go:37:4: s.routes undefined (type *server has no field or method routes)
    exit 3

## Usage

    muxclash [-fail] [-json] [DIR ...]

- With no argument it checks `.` and the packages below it, like `go list ./...`. `DIR/...` works too, and a `.go` file checks its directory.
- `-fail` exits 1 when there are findings. Notes never fail the run.
- `-json` prints the counts, every finding with its kind, effect, file, line, pattern, the other registration, the mux, the binary and the conditions, the notes, and the reasons when the input can't be trusted.
- Exit code 2 means bad usage. **Exit code 3 means the input can't be trusted**, with or without `-fail`: a path that doesn't exist or isn't a directory, a Go file that doesn't parse, doesn't type-check or doesn't end with a newline, a go.mod with no go line, modules missing from the cache, a go line newer than the local Go, no package importing net/http, or no route whose pattern and mux muxclash can read. It prints why and no result.

## What it reports

| Kind | Effect | Meaning |
|---|---|---|
| CONFLICT | panic at startup | Two patterns on the same mux that net/http won't hold together, with net/http's explanation. Also exact duplicates on the old mux ("http: multiple registrations") |
| INVALID | panic at startup | A pattern net/http can't parse, or a nil handler |
| LEGACY | route never matches | A pattern with a method or `{wildcard}` in a binary that uses the Go 1.21 mux, from a go line below 1.22 or `httpmuxgo121=1` |
| PATHVALUE | always `""` | `r.PathValue("name")` in a handler none of whose registered patterns has `{name}` |

All kinds count for `-fail`. It finds `http.Handle`, `http.HandleFunc`, `ServeMux.Handle` and `ServeMux.HandleFunc`, including through an embedded `ServeMux`, in the module and in the `init` functions of everything it imports. The "runs from" lines show the call chain and conditions; two registrations in different branches of one `if` or `switch`, or before and after `if cond { return }`, are never compared. Conflicts on `http.DefaultServeMux` count only between packages that one `main` package links, so two binaries in one module can both register `/metrics`.

## Limits

- **Only routes it can read.** Patterns must be constants, concatenations of constants and string parameters, or values from a loop over a string literal list. `fmt.Sprintf`, `path.Join`, config values and route tables are skipped, and each one is listed as a NOTE.
- **Only muxes it can follow.** A mux passed through an interface (virtual-kubelet's own `ServeMux` interface is one), stored in a map, or handed to a function with no source is a NOTE. Routers such as chi, gorilla/mux, gin and echo aren't checked.
- **Struct fields are one mux.** Every instance of a struct shares one key, so routes added to two instances are compared. To avoid false conflicts, the same statement and pattern reached through two call chains is reported only on `http.DefaultServeMux` or a package variable.
- **Calls through interfaces and function values aren't followed.** Middleware that wraps exactly one handler, such as `logged(h)`, is followed for PATHVALUE. A helper that reads `r.PathValue` for the handler isn't.
- **The rules of the local Go.** Conflicts are decided by the net/http that built muxclash, and the standard library it reads is the one `go env GOROOT` points to. With `run.sh` or `go run` both are the Go you build with. Test files aren't read.
- **Static only.** A conflict under conditions that can never be true at once in practice is still reported, with the conditions listed so you can judge.

## FAQ

**What does "pattern conflicts with pattern" mean in Go?** Since Go 1.22, `http.ServeMux` refuses two patterns when neither is more specific than the other, for example `/mcp` (any method, specific path) and `GET /` (one method, general path), and panics when the second is registered. Add a method to the first (`GET /mcp`, `POST /mcp`) or make the second exact with `GET /{$}`.

**Why does importing net/http/pprof make my service panic?** From Go 1.23 on, `net/http/pprof` registers `GET /debug/pprof/` on `http.DefaultServeMux` in `init`. A route under `/debug/pprof/` with no method, from your code or a dependency, conflicts with it. Give the route a method, or serve pprof from its own mux.

**Why does `r.PathValue` return an empty string?** Either the pattern has no wildcard with that name, or the binary uses the old mux because go.mod says `go 1.21` or lower. muxclash reports both.

**Does `go vet` catch this?** No. `go vet` has no ServeMux checks. The `httpmux` analyzer in golang.org/x/tools reports Go 1.22 patterns in modules with an older go line, the LEGACY case, and isn't part of `go vet`. Neither checks conflicts.

**Do my tests catch it?** Only if a test builds the mux with every optional route on. Most of the real cases above were routes behind a setting that tests left off.

**Is it an MCP server?** No. It's a skill with Go source and a CLI, so Go is all it needs.

## Tested on

- **net/http itself:** every finding in `examples/shop` is shown by a test in that module, `examples/healthy` serves every route with every feature on, and `examples/legacy` gets a 404. `tests/` runs those tests and the shop binary.
- **Real reports, 2026-12-09:**
  - gotodon at `414c676`, its default branch: muxclash reports the `GET /api/v1/streaming/{stream...}` conflict under `if streamingHub != nil`, the same pair as the panic in its issue 144. I didn't run gotodon, which needs Postgres and Redis.
  - gghstats `v1.7.1` (`065f56a`): muxclash reports `/mcp` and `/mcp/` against `GET /`, under `if cfg.MCPHandler != nil` and `if !cfg.APIOnly`. I built it and ran `gghstats serve --demo --mcp`, which panicked with `pattern "/mcp" ... conflicts with pattern "GET /"`. At `v1.7.3` (`2621eea`), which registers `/mcp` per method in a loop, muxclash reports nothing and the binary passed route registration.
  - A module with only `net/http/pprof` and `github.com/grafana/pyroscope-go/godeltaprof/http/pprof` v0.1.7 imported, as in Grafana Agent issue 6972: muxclash reports three conflicts between pprof's `init` and godeltaprof's `init`, and the binary panics at startup with the same message. With godeltaprof v0.1.12 it reports nothing, lists the three godeltaprof routes it can't read as NOTEs, and the binary starts.
- **No findings, 2026-12-09,** at their default branches: miniflux `fecdf09`, node_exporter `bc4cd4e`, litestream `f0d0c5d`, caddy `23ef0d1`, pkgsite `1ba9f71` and zoekt `d3b208e`. On caddy, a first version reported 9 false conflicts because one function stores a new mux in the same struct field for the local and remote admin servers; that case is now a unit test.
- **Missed:** virtual-kubelet at `0ebb6bc4` registers `/` twice through its own `ServeMux` interface (its pull request 1468 fixes it). muxclash lists those calls as NOTEs and reports no conflict.
- **Refused with exit 3, as designed:** tailscale `dbe00de` (its go line needs a newer Go than the 1.27.4 here) and syncthing `4700408` (a generated file is missing until `go generate` runs).
- **Bad input exits 3:** every Go file and go.mod of the three examples, one at a time with the others real, replaced by an empty file, binary garbage, its first half, and a build log, with and without `-fail`; a build log, a missing path and an empty directory as the argument; a file without a final newline, a type error, a cut at a line end, a go.mod with no go line, a missing module, a module without net/http, one with no routes and one whose only pattern is built at run time.
- The unit and integration tests pass with Go 1.27.4 (with `-race`) and Go 1.22.12 on Linux arm64.

Not tested: Windows and macOS, Go versions other than those two, modules using cgo in packages that serve HTTP, a fresh Claude session using the skill, and `go run ...@v0.1.0`, which needs the published tag.

## Contributing

Contributions are welcome, from people and from people working with AI agents. See [CONTRIBUTING.md](CONTRIBUTING.md). Good first issues are [listed here](https://github.com/GillMacedo/muxclash/issues?q=is%3Aissue+is%3Aopen+label%3A%22good+first+issue%22).

### How pull requests work

1. **Open a PR.** Fork the repo, work on a branch, and keep it to one change. Write a title that says what changes for users, because it becomes the changelog line: `feat:` goes under Added and `fix:` under Fixed.
2. **Automatic check.** Code changes need tests, and `make test` must pass. Changes over 30 lines need a linked open issue (`Closes #<number>`), and a PR can have at most 800 changed lines. If something is missing, a comment tells you what to fix.
3. **Review.** Claude reviews each PR automatically. Code PRs also get a security review and are tested in a sandbox. The review then merges the PR or asks for changes, and a small problem may become a follow-up issue instead. A PR with no new commit 14 days after a change request is closed, and you can reopen it. PRs that change CI, agent settings, npm or Python dependencies, vendored code or build files can't be merged this way, and a comment says so. The same goes for anything the security review doesn't clear.
4. **Release.** A merge that changes what users install becomes a new version within about two hours, with a GitHub Release and, if the project has one, its npm package. Docs and CI changes wait for the next release.

## AI disclosure

This project was largely generated with Claude Code and reviewed by its maintainer.

## About me

I'm Giulliano Macedo, and I build developer tools at GoTech Solutions. Follow along or get in touch:

- GitHub: [GillMacedo](https://github.com/GillMacedo)
- LinkedIn: [giulliano](https://www.linkedin.com/in/giulliano/)
- X: [@giumacedo](https://x.com/giumacedo)

If `muxclash` saved you some prompts, a star helps others find it.

---

Built by [Giulliano Macedo](https://github.com/GillMacedo), GoTech Solutions · [LinkedIn](https://www.linkedin.com/in/giulliano/) · [X](https://x.com/giumacedo)
