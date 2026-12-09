package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// writeModule creates a module in a temporary directory. files maps a
// slash-separated path to its content; go.mod defaults to go 1.22.
func writeModule(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	if _, ok := files["go.mod"]; !ok {
		files["go.mod"] = "module example.com/m\n\ngo 1.22\n"
	}
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func runJSON(t *testing.T, args ...string) (*report, int, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(append([]string{"-json"}, args...), &out, &errb)
	rep := &report{}
	if err := json.Unmarshal(out.Bytes(), rep); err != nil {
		t.Fatalf("bad JSON (exit %d): %v\n%s\n%s", code, err, out.String(), errb.String())
	}
	return rep, code, out.String()
}

func runText(t *testing.T, args ...string) (string, int) {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(args, &out, &errb)
	return out.String() + errb.String(), code
}

func kinds(rep *report) []string {
	var out []string
	for _, f := range rep.Findings {
		out = append(out, f.Kind+" "+f.Pattern)
	}
	return out
}

func expectFindings(t *testing.T, dir string, want ...string) *report {
	t.Helper()
	rep, code, raw := runJSON(t, dir)
	if code != exitOK {
		t.Fatalf("exit %d, want 0\n%s", code, raw)
	}
	got := kinds(rep)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("findings:\n%s\nwant:\n%s\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"), raw)
	}
	return rep
}

const header = "package main\n\nimport (\n\t\"net/http\"\n\t\"os\"\n)\n\nvar _ = os.Getenv\n\nfunc h(w http.ResponseWriter, r *http.Request) {}\n\n"

func TestConflictUnconditional(t *testing.T) {
	dir := writeModule(t, map[string]string{"main.go": header + `func main() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /a/", h)
	mux.HandleFunc("GET /a/{rest...}", h)
	http.ListenAndServe(":0", mux)
}
`})
	rep := expectFindings(t, dir, `CONFLICT GET /a/{rest...}`)
	f := rep.Findings[0]
	if f.Other == nil || f.Other.Pattern != "GET /a/" || !strings.Contains(f.Message, "matches the same requests") {
		t.Fatalf("bad finding: %+v", f)
	}
}

func TestExclusiveBranchesStayQuiet(t *testing.T) {
	dir := writeModule(t, map[string]string{"main.go": header + `func main() {
	mux := http.NewServeMux()
	if os.Getenv("A") != "" {
		mux.HandleFunc("/x", h)
	} else {
		mux.HandleFunc("/x", h)
	}
	switch os.Getenv("B") {
	case "1":
		mux.HandleFunc("/y", h)
	case "2":
		mux.HandleFunc("/y", h)
	}
	if os.Getenv("C") != "" {
		mux.HandleFunc("/z", h)
		return
	}
	mux.HandleFunc("/z", h)
}
`})
	expectFindings(t, dir)
}

func TestConditionalConflictIsReported(t *testing.T) {
	dir := writeModule(t, map[string]string{"main.go": header + `func main() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", h)
	if os.Getenv("MCP") != "" {
		mux.HandleFunc("/mcp", h)
	}
}
`})
	rep := expectFindings(t, dir, `CONFLICT /mcp`)
	if len(rep.Findings[0].When) != 1 || !strings.Contains(rep.Findings[0].When[0], `os.Getenv("MCP")`) {
		t.Fatalf("condition not reported: %+v", rep.Findings[0].When)
	}
}

// A helper that registers on its parameter is checked once per mux it gets.
func TestHelperPerCallSite(t *testing.T) {
	dir := writeModule(t, map[string]string{"main.go": header + `func health(mux *http.ServeMux) { mux.HandleFunc("/healthz", h) }

func main() {
	public := http.NewServeMux()
	admin := http.NewServeMux()
	health(public)
	health(admin)
	public.HandleFunc("GET /{$}", h)
	admin.HandleFunc("/healthz", h)
}
`})
	rep := expectFindings(t, dir, `CONFLICT /healthz`)
	if !strings.Contains(rep.Findings[0].Mux, "admin") {
		t.Fatalf("wrong mux: %s", rep.Findings[0].Mux)
	}
}

// Patterns passed to a closure, a struct field mux and a method value.
func TestClosureFieldAndMethod(t *testing.T) {
	dir := writeModule(t, map[string]string{"main.go": header + `type server struct{ mux *http.ServeMux }

func (s *server) get(w http.ResponseWriter, r *http.Request) {}

func (s *server) routes() {
	handle := func(p string, f http.HandlerFunc) { s.mux.Handle(p, f) }
	handle("GET /items/{id}", s.get)
	handle("GET /items/{name}", s.get)
}

func main() {
	s := &server{mux: http.NewServeMux()}
	s.routes()
}
`})
	expectFindings(t, dir, `CONFLICT GET /items/{name}`)
}

func TestEmbeddedMux(t *testing.T) {
	dir := writeModule(t, map[string]string{"main.go": header + `type router struct{ *http.ServeMux }

func main() {
	r := router{http.NewServeMux()}
	r.HandleFunc("/a", h)
	r.HandleFunc("/a", h)
}
`})
	expectFindings(t, dir, `CONFLICT /a`)
}

func TestLoopOverMethods(t *testing.T) {
	dir := writeModule(t, map[string]string{"main.go": header + `func main() {
	mux := http.NewServeMux()
	for _, m := range []string{"GET", "POST"} {
		mux.HandleFunc(m+" /mcp", h)
	}
	mux.HandleFunc("POST /mcp", h)
}
`})
	expectFindings(t, dir, `CONFLICT POST /mcp`)
}

// Two binaries each register /metrics on the default mux: no conflict.
func TestSeparateBinaries(t *testing.T) {
	files := map[string]string{
		"lib/lib.go":    "package lib\n\nimport \"net/http\"\n\nfunc Metrics() { http.HandleFunc(\"/metrics\", func(http.ResponseWriter, *http.Request) {}) }\n",
		"cmd/a/main.go": "package main\n\nimport (\n\t\"net/http\"\n\n\t\"example.com/m/lib\"\n)\n\nfunc main() {\n\tlib.Metrics()\n\thttp.HandleFunc(\"/a\", nil2)\n}\n\nfunc nil2(http.ResponseWriter, *http.Request) {}\n",
		"cmd/b/main.go": "package main\n\nimport \"net/http\"\n\nfunc main() { http.HandleFunc(\"/metrics\", f) }\n\nfunc f(http.ResponseWriter, *http.Request) {}\n",
	}
	expectFindings(t, writeModule(t, files))
	files["cmd/a/main.go"] = strings.Replace(files["cmd/a/main.go"], `"/a"`, `"/metrics"`, 1)
	rep := expectFindings(t, writeModule(t, files), `CONFLICT /metrics`)
	if rep.Findings[0].Binary != "example.com/m/cmd/a" {
		t.Fatalf("binary = %q", rep.Findings[0].Binary)
	}
}

// goVersionAtLeast asks the go command that muxclash runs, since that is
// the standard library it reads.
func goMinor(t *testing.T) int {
	out, err := exec.Command("go", "env", "GOVERSION").Output()
	if err != nil {
		t.Fatal(err)
	}
	return versionParts(strings.TrimPrefix(strings.TrimSpace(string(out)), "go"))[1]
}

// net/http/pprof registers "GET /debug/pprof/" from Go 1.23 on, and
// "/debug/pprof/" before. A route under it with no method conflicts only
// with the first.
func TestPprofInit(t *testing.T) {
	dir := writeModule(t, map[string]string{"main.go": "package main\n\nimport (\n\t\"net/http\"\n\t_ \"net/http/pprof\"\n)\n\nfunc main() {\n\thttp.HandleFunc(\"/debug/pprof/extra\", func(http.ResponseWriter, *http.Request) {})\n}\n"})
	if goMinor(t) >= 23 {
		rep := expectFindings(t, dir, `CONFLICT /debug/pprof/extra`)
		if rep.Findings[0].Other.Package != "net/http/pprof" {
			t.Fatalf("other = %+v", rep.Findings[0].Other)
		}
	} else {
		expectFindings(t, dir)
	}
}

// In legacy mode pprof takes its "/debug/pprof/" branch, so registering it
// again is a duplicate.
func TestLegacyMode(t *testing.T) {
	dir := writeModule(t, map[string]string{
		"go.mod":  "module example.com/m\n\ngo 1.21\n",
		"main.go": "package main\n\nimport (\n\t\"net/http\"\n\t_ \"net/http/pprof\"\n)\n\nfunc h(http.ResponseWriter, *http.Request) {}\n\nfunc main() {\n\thttp.HandleFunc(\"/debug/pprof/\", h)\n\thttp.HandleFunc(\"POST /hook\", h)\n\thttp.HandleFunc(\"/plain\", h)\n}\n",
	})
	rep := expectFindings(t, dir, `CONFLICT /debug/pprof/`, `LEGACY POST /hook`)
	if !strings.Contains(rep.Findings[0].Message, "multiple registrations") {
		t.Fatalf("message: %s", rep.Findings[0].Message)
	}
}

func TestPathValue(t *testing.T) {
	dir := writeModule(t, map[string]string{"main.go": header + `func get(w http.ResponseWriter, r *http.Request) { _ = r.PathValue("userID") }
func del(w http.ResponseWriter, r *http.Request) { _ = r.PathValue("id") }
func files(w http.ResponseWriter, r *http.Request) { _ = r.PathValue("name") }

func wrap(next http.HandlerFunc) http.HandlerFunc { return next }

func main() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /users/{userID}", get)
	mux.Handle("DELETE /users/{userID}", wrap(del))
	mux.HandleFunc("GET /files/", files)
	mux.HandleFunc("GET /files/{name}", files)
}
`})
	rep := expectFindings(t, dir, `PATHVALUE DELETE /users/{userID}`)
	if !strings.Contains(rep.Findings[0].Message, `r.PathValue("id")`) {
		t.Fatalf("message: %s", rep.Findings[0].Message)
	}
}

func TestInvalid(t *testing.T) {
	dir := writeModule(t, map[string]string{"main.go": header + `func main() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /a/{id", h)
	mux.Handle("/b", nil)
}
`})
	expectFindings(t, dir, `INVALID GET /a/{id`, `INVALID /b`)
}

func TestHealthyExitsZeroWithFail(t *testing.T) {
	dir := writeModule(t, map[string]string{"main.go": header + `func main() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", h)
	mux.HandleFunc("GET /items/{id}", h)
	mux.HandleFunc("POST /items", h)
}
`})
	out, code := runText(t, "-fail", dir)
	if code != exitOK || !strings.Contains(out, "No problems found") {
		t.Fatalf("exit %d\n%s", code, out)
	}
}

func TestFindingsExitOneWithFail(t *testing.T) {
	dir := writeModule(t, map[string]string{"main.go": header + "func main() {\n\thttp.HandleFunc(\"/a\", h)\n\thttp.HandleFunc(\"/a\", h)\n}\n"})
	if _, code := runText(t, dir); code != exitOK {
		t.Fatalf("without -fail: exit %d", code)
	}
	if _, code := runText(t, "-fail", dir); code != exitFindings {
		t.Fatalf("with -fail: exit %d", code)
	}
}

const goodMain = header + "func main() {\n\tmux := http.NewServeMux()\n\tmux.HandleFunc(\"GET /a\", h)\n}\n"

const buildLog = `# example.com/m
./main.go:12:2: undefined: handler
FAIL	example.com/m [build failed]
`

// Input muxclash can't trust must give exit 3 and no result, with and
// without -fail.
func TestUntrusted(t *testing.T) {
	half := goodMain[:len(goodMain)/2]
	cases := map[string]map[string]string{
		"empty file":          {"main.go": ""},
		"garbage":             {"main.go": "\x00\x01\xffgarbage\x7f not go at all {{{"},
		"cut in half":         {"main.go": half},
		"build log":           {"main.go": buildLog},
		"no final newline":    {"main.go": strings.TrimSuffix(goodMain, "\n")},
		"type error":          {"main.go": goodMain + "\nvar _ = undefinedThing\n"},
		"cut at line end":     {"main.go": header + "func main() {\n\tmux := http.NewServeMux()\n\tmux.HandleFunc(\"GET /a\", h)\n"},
		"no net/http":         {"main.go": "package main\n\nfunc main() {}\n"},
		"no registrations":    {"main.go": "package main\n\nimport \"net/http\"\n\nfunc main() { http.ListenAndServe(\":0\", nil) }\n"},
		"only dynamic":        {"main.go": header + "func main() {\n\thttp.HandleFunc(os.Getenv(\"P\"), h)\n}\n"},
		"missing dependency":  {"go.mod": "module example.com/m\n\ngo 1.22\n\nrequire example.invalid/dep v1.0.0\n", "main.go": "package main\n\nimport (\n\t\"net/http\"\n\n\t\"example.invalid/dep\"\n)\n\nfunc main() { http.HandleFunc(dep.P, nil) }\n"},
		"broken go.mod":       {"go.mod": "this is not a go.mod\n", "main.go": goodMain},
		"empty go.mod":        {"go.mod": "", "main.go": goodMain},
		"go.mod cut":          {"go.mod": "module example.com/m\n", "main.go": goodMain},
		"one bad file of two": {"main.go": goodMain, "other.go": "package main\n\nfunc broken( {\n"},
	}
	for name, files := range cases {
		t.Run(name, func(t *testing.T) {
			dir := writeModule(t, files)
			for _, args := range [][]string{{dir}, {"-fail", dir}} {
				out, code := runText(t, args...)
				if code != exitUntrusted || !strings.Contains(out, "No result") || strings.Contains(out, "No problems found") {
					t.Fatalf("%v: exit %d\n%s", args, code, out)
				}
			}
			rep, code, _ := runJSON(t, dir)
			if code != exitUntrusted || len(rep.Untrusted) == 0 || len(rep.Findings) != 0 {
				t.Fatalf("json: exit %d %+v", code, rep)
			}
		})
	}
}

func TestUntrustedPaths(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "build.log")
	os.WriteFile(logFile, []byte(buildLog), 0o644)
	empty := filepath.Join(dir, "empty")
	os.Mkdir(empty, 0o755)
	noMod := filepath.Join(dir, "nomod")
	os.Mkdir(noMod, 0o755)
	os.WriteFile(filepath.Join(noMod, "main.go"), []byte(goodMain), 0o644)
	for _, p := range []string{logFile, empty, noMod, filepath.Join(dir, "missing")} {
		for _, args := range [][]string{{p}, {"-fail", p}} {
			out, code := runText(t, args...)
			if code != exitUntrusted || !strings.Contains(out, "No result") {
				t.Fatalf("%v: exit %d\n%s", args, code, out)
			}
		}
	}
}

func TestUsage(t *testing.T) {
	if _, code := runText(t, "-nope"); code != exitUsage {
		t.Fatalf("exit %d", code)
	}
}

func TestHelpers(t *testing.T) {
	if !enhancedMuxWorks() {
		t.Fatal("test binary should use the Go 1.22 mux")
	}
	for p, want := range map[string]bool{"GET /a": true, "/a/{id}": true, "/a": false, "example.com/": false, "POST /": true} {
		if enhancedLooking(p) != want {
			t.Errorf("enhancedLooking(%q) = %v", p, !want)
		}
	}
	w := wildcards("GET example.com/a/{x}/{$}/{rest...}")
	if !w["x"] || !w["rest"] || w["$"] || len(w) != 2 {
		t.Errorf("wildcards = %v", w)
	}
	if !versionLess("1.21.3", "1.22") || versionLess("1.22rc1", "1.22") || versionLess("1.23", "1.22") {
		t.Error("versionLess")
	}
	if got := explanation("pattern \"a\" (registered at x) conflicts with pattern \"b\" (registered at y):\n\tA matches B"); got != "A matches B" {
		t.Errorf("explanation = %q", got)
	}
}

// One registering function called twice: a double registration on the
// default mux, and nothing for a struct field that holds a new mux each time.
func TestCalledTwice(t *testing.T) {
	dir := writeModule(t, map[string]string{"main.go": header + `type admin struct{ mux *http.ServeMux }

func newAdmin() *admin {
	a := &admin{mux: http.NewServeMux()}
	a.mux.HandleFunc("/config/", h)
	return a
}

func metrics() { http.HandleFunc("/metrics", h) }

func main() {
	local := newAdmin()
	remote := newAdmin()
	_, _ = local, remote
	metrics()
	if os.Getenv("X") != "" {
		metrics()
	}
}
`})
	expectFindings(t, dir, `CONFLICT /metrics`)
}
