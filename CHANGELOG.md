# Changelog

All notable changes are documented here, in [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) format. This project uses [Semantic Versioning](https://semver.org/).

## [Unreleased]

## [0.1.0] - 2026-12-09
### Added
- Reads a Go module with `go list` and `go/types`, without building or running it, and finds every `http.Handle`, `http.HandleFunc`, `ServeMux.Handle` and `ServeMux.HandleFunc` call in code that can run, including `init` functions of dependencies and the standard library
- Follows muxes through variables, struct fields, embedded fields, function parameters and results, and patterns through constants, concatenation, string parameters, closures and loops over string literals
- `CONFLICT` for patterns on one mux that net/http refuses to hold together, checked with a real `http.ServeMux`, with the calls and conditions that lead to each registration, and skipping registrations in different branches of one `if` or `switch`
- `INVALID` for patterns net/http can't parse and nil handlers, `LEGACY` for Go 1.22 patterns in binaries that use the Go 1.21 mux, and `PATHVALUE` for `r.PathValue` names no pattern of the handler has
- Conflicts on `http.DefaultServeMux` and package variables are only reported between packages one `main` package links
- Exit code 3 for input that can't be trusted: files that don't parse, type-check or end with a newline, a go.mod without a go line, missing modules, no net/http, or no readable route
- `-fail` and `-json` options
- Claude Code plugin with the `checking-servemux-routes` skill
