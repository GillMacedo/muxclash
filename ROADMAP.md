# Roadmap

## Next
- Follow routes registered through an interface when every value assigned to it is a `*http.ServeMux` (virtual-kubelet's `ServeMux` interface is one case it misses today)
- Patterns built with `fmt.Sprintf` or `path.Join` from constants
- Report a registering function called twice on the same local mux
- A Markdown output for pull request comments, listing only findings in changed lines

## Later
- An option to read `_test.go` files
- Wrappers that pass a pattern straight to `ServeMux.Handle`, such as small route-group helpers
