# muxclash plugin

This plugin adds the `checking-servemux-routes` skill to Claude Code. When you ask why a Go service panics at startup with `pattern ... conflicts with pattern ...`, why a route returns 404, why `r.PathValue` is empty, or ask for a review of code that adds `http.Handle`, `http.HandleFunc` or `ServeMux` routes, Claude runs the bundled `scripts/run.sh`, which builds muxclash from the Go files next to it. muxclash reads and type-checks the module's source, without running it, and asks net/http itself whether each pair of routes on the same mux conflicts. It needs Go 1.22 or newer and the module's dependencies in the module cache. See the repository README for examples and limits.

Install it with:

    claude plugin marketplace add GillMacedo/muxclash
    claude plugin install muxclash@muxclash-marketplace
