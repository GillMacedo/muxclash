# muxclash

Claude Code skill and Go CLI that reads a Go module's source and reports net/http ServeMux registrations that panic at startup (patterns that conflict on the same mux, invalid patterns, nil handlers), patterns the Go 1.21 mux treats as literal text, and r.PathValue calls that name a wildcard the route doesn't have.

## Architecture
`plugin/scripts/` holds the tool, standard library only, built by `run.sh` or `go run ./plugin/scripts`. `load.go` runs `go list -e -json -deps ./...` with `GOPROXY=off`, parses every package and type-checks it from source with `go/types`; packages that can't reach net/http are checked without function bodies. It also refuses input that can't be trusted. `analyze.go` walks each function body: it records registrations, which mux each one goes to (variable, field, NewServeMux call, function result, DefaultServeMux, or a parameter), the pattern as constant parts and string parameters, the handler, the conditions on the way, and the static calls. `check.go` builds per-function summaries, substitutes arguments at each call site, joins aliases of the same mux, and checks pairs with a real `http.ServeMux` (`muxPanic`). `main.go` has flags, exit codes and text output. `plugin/skills/checking-servemux-routes/SKILL.md` tells Claude how to use it. See `docs/architecture.md`.

## Commands
- `make test`: gofmt, vet, unit tests and integration tests in `tests/` (with `-race`)
- `make lint`: plugin and marketplace validation
- `make demo`: run on the examples

## Conventions
- Standard library only. The tool never builds, runs or downloads the code it checks; `go list` runs with `GOPROXY=off` and `GOTOOLCHAIN=local`.
- net/http decides conflicts and pattern errors. Don't reimplement its rules; register the patterns on a fresh mux and read the panic.
- Unknown is never clean: a file that doesn't parse or type-check, a go.mod without a go line, missing modules, no net/http, no registrations, or no readable pattern exits 3 with no result. Every new input needs tests for empty, garbage, cut-off and build-log versions.
- When muxclash can't tell a pattern or a mux, it skips the registration and adds a NOTE. It never guesses a finding.
- The findings in `examples/shop` are shown to happen with net/http by tests in that module, and `examples/healthy` must stay quiet.
- Exit codes are part of the interface: 0, 1 with `-fail`, 2 usage, 3 untrusted.

## Do and don't
- Do quote net/http's own panic text in messages.
- Don't claim a finding on a real project in the README without checking it by hand.

## Definition of done
`make test` and `make lint` pass, and `ROADMAP.md`, `CHANGELOG.md` and docs are updated when relevant.
