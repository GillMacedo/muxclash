# Architecture

    DIR --> load.go: go list -e -json -deps ./... (GOPROXY=off, GOTOOLCHAIN=local, GOWORK=off)
                     package errors, cut go.mod, missing modules --> exit 3
                     parse every file; type-check every package from source with go/types
                     (packages that can't reach net/http without function bodies)
                     parse or type errors in the module or in packages that reach net/http --> exit 3
        --> analyze.go: one walk per function body
                     registrations: mux ref, pattern parts, handler, conditions
                     calls to functions with bodies: mux, string and handler arguments
                     joins: assignments, struct literals and returns that make two names one mux
        --> check.go: summaries (registrations of a function and everything it calls, with
                     the callee's parameters replaced by the caller's arguments)
                     taken from the functions nothing reachable calls
                     union-find over mux keys; pairs checked with a real http.ServeMux
        --> main.go: per main package (links and GODEBUG mode), findings, notes, exit codes

- **Mux keys.** A registration goes to `http.DefaultServeMux`, a package variable, a struct field, a local variable, an `http.NewServeMux()` call, a function's result, or a parameter. Parameters are replaced at each call site, so a helper called with two muxes checks each separately. Assignments, struct literals and returns join keys with union-find. A field is one key for every instance of the struct; to avoid false conflicts, the same statement and pattern reached through two call chains is only reported on a global mux.
- **Patterns.** Constants, `+`, string parameters (replaced at call sites), local variables assigned constants, and loops over a slice literal of constant strings, where every value is a separate registration. Anything else is a NOTE.
- **Conditions.** Each registration carries the `if`, `switch`, loop, goroutine and call frames above it. Frames from different branches of one statement make a pair exclusive, including the rest of a block after `if cond { return }`.
- **Standard library and dependencies.** `init` functions of every package are roots. `godebug.New("httpmuxgo121").Value()` comparisons are evaluated for the mode being checked, so `net/http/pprof` and `expvar` register what they would at run time with the local Go version.
- **Modes.** A main package uses the Go 1.21 mux when `go list` reports `httpmuxgo121=1` in its `DefaultGODEBUG`. Without a main package, the module's go line decides. In that mode, conflicts are exact duplicates and Go 1.22 patterns are LEGACY.
- **Linking.** Conflicts are only checked between registrations whose packages one main package links.
- **net/http decides.** `muxPanic` registers patterns on a fresh `http.ServeMux` inside `recover`. muxclash's own build uses the Go 1.22 mux (`//go:debug httpmuxgo121=0` in `main.go`), and refuses to run if it doesn't.
- **Exit codes.** 0 done, 1 with `-fail` when there are findings, 2 usage, 3 any input that can't be trusted.

Key choices are in `decisions/`.
