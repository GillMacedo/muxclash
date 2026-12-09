Add this case to what muxclash reports: $ARGUMENTS

1. Show it happens with net/http first: add the mistake to `examples/shop` with a test in that module that shows the panic, the 404 or the empty value, and run `go test ./...` there. Add the correct version to `examples/healthy`, which must stay quiet.
2. Change `plugin/scripts/analyze.go` or `plugin/scripts/check.go`. Let net/http decide where it can (`muxPanic` registers patterns on a real ServeMux), and quote its panic text.
3. Add unit tests in `plugin/scripts/muxclash_test.go`, including a healthy version that must stay quiet, and update `tests/integration_test.go`.
4. Run muxclash on a few open-source Go services that use ServeMux and check every new finding by hand before claiming it in the README.
5. Add the kind to the README table and to `CHANGELOG.md`, then run `make test`.
