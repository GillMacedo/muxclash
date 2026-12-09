# 2. Let net/http decide conflicts

Status: accepted, 2026-12-09

ServeMux's conflict rules (methods, hosts, wildcards, `{$}`, trailing slashes) are subtle and changed between releases. muxclash doesn't reimplement them. It registers the two patterns on a fresh `http.ServeMux` and reports net/http's own panic text. The cost is that the rules are those of the Go that built muxclash; `run.sh` and `go run` use the same toolchain as the user's builds, so this is normally the right version.
