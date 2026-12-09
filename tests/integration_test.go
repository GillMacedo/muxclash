// Package tests builds muxclash, runs it on the example modules, and checks
// with the real net/http that what it reports happens.
package tests

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

var bin string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "muxclash-it")
	if err != nil {
		panic(err)
	}
	name := "muxclash"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	bin = filepath.Join(dir, name)
	cmd := exec.Command("go", "build", "-o", bin, "../plugin/scripts")
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		panic(err)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

type finding struct {
	Kind, File, Pattern, Message string
	Line                         int
}

type report struct {
	Untrusted []string
	Findings  []finding
}

func exitCode(err error, t *testing.T) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	if err != nil {
		t.Fatal(err)
	}
	return 0
}

func muxclash(t *testing.T, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir = ".."
	out, err := cmd.CombinedOutput()
	return string(out), exitCode(err, t)
}

func findings(t *testing.T, dir string) []string {
	t.Helper()
	out, code := muxclash(t, "-json", dir)
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	var rep report
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range rep.Findings {
		got = append(got, f.Kind+" "+filepath.ToSlash(f.File)+":"+itoa(f.Line))
	}
	return got
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func goMinor(t *testing.T) int {
	out, err := exec.Command("go", "env", "GOVERSION").Output()
	if err != nil {
		t.Fatal(err)
	}
	v := strings.TrimPrefix(strings.TrimSpace(string(out)), "go")
	parts := strings.Split(v, ".")
	n := 0
	for _, c := range parts[1] {
		if c < '0' || c > '9' {
			break
		}
		n = n*10 + int(c-'0')
	}
	return n
}

func TestShopFindings(t *testing.T) {
	want := []string{
		"CONFLICT examples/shop/cmd/shop/main.go:45",
		"CONFLICT examples/shop/cmd/shop/main.go:51",
		"CONFLICT examples/shop/internal/api/api.go:23",
		"PATHVALUE examples/shop/internal/api/api.go:39",
	}
	if goMinor(t) < 23 {
		// net/http/pprof registers "/debug/pprof/" without a method
		// before Go 1.23, which doesn't conflict with heap-delta.
		want = append(want[:1], want[2:]...)
	}
	got := findings(t, "examples/shop")
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestHealthyAndLegacy(t *testing.T) {
	if out, code := muxclash(t, "-fail", "examples/healthy"); code != 0 || !strings.Contains(out, "No problems found") {
		t.Fatalf("healthy: exit %d\n%s", code, out)
	}
	if got := findings(t, "examples/legacy"); strings.Join(got, ",") != "LEGACY examples/legacy/main.go:14" {
		t.Fatalf("legacy: %v", got)
	}
	if _, code := muxclash(t, "-fail", "examples/shop"); code != 1 {
		t.Fatalf("shop -fail: exit %d", code)
	}
}

// The examples' own tests show each finding happen with net/http.
func TestExamplesRuntime(t *testing.T) {
	for _, ex := range []string{"shop", "healthy", "legacy"} {
		cmd := exec.Command("go", "test", "-count=1", "./...")
		cmd.Dir = filepath.Join("..", "examples", ex)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", ex, err, out)
		}
	}
	// The shop binary starts with the defaults and panics with MCP on.
	run := func(env ...string) (string, int) {
		cmd := exec.Command("go", "run", "./cmd/shop", "-check")
		cmd.Dir = filepath.Join("..", "examples", "shop")
		cmd.Env = append(os.Environ(), env...)
		out, err := cmd.CombinedOutput()
		return string(out), exitCode(err, t)
	}
	if out, code := run(); code != 0 || !strings.Contains(out, "routes registered") {
		t.Fatalf("default: exit %d\n%s", code, out)
	}
	if out, code := run("SHOP_MCP=1"); code == 0 || !strings.Contains(out, `panic: pattern "/mcp"`) {
		t.Fatalf("mcp: exit %d\n%s", code, out)
	}
	cmd := exec.Command("go", "run", ".", "-check")
	cmd.Dir = filepath.Join("..", "examples", "healthy")
	cmd.Env = append(os.Environ(), "ALL=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("healthy with every feature: %v\n%s", err, out)
	}
}

const buildLog = "# example.com/shop/cmd/shop\ncmd/shop/main.go:45:3: undefined: api.Stream\nFAIL\texample.com/shop/cmd/shop [build failed]\n"

func copyDir(t *testing.T, src string) string {
	t.Helper()
	dst := t.TempDir()
	err := filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	return dst
}

// Every file muxclash reads, replaced one at a time with an empty file,
// garbage, its first half, or a build log, gives exit 3 and no result, with
// and without -fail. The other files stay real.
func TestBrokenInputIsNeverClean(t *testing.T) {
	for _, ex := range []string{"shop", "healthy", "legacy"} {
		src, _ := filepath.Abs(filepath.Join("..", "examples", ex))
		var files []string
		filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
			if err == nil && !info.IsDir() && (strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") || filepath.Base(p) == "go.mod") {
				rel, _ := filepath.Rel(src, p)
				files = append(files, rel)
			}
			return nil
		})
		for _, rel := range files {
			orig, _ := os.ReadFile(filepath.Join(src, rel))
			for name, body := range map[string]string{
				"empty":     "",
				"garbage":   "\x00\xff\xfe binary garbage \x01{{{",
				"half":      string(orig[:len(orig)/2]),
				"build log": buildLog,
			} {
				dir := copyDir(t, src)
				os.WriteFile(filepath.Join(dir, rel), []byte(body), 0o644)
				for _, args := range [][]string{{dir}, {"-fail", dir}} {
					out, code := muxclash(t, args...)
					if code != 3 || !strings.Contains(out, "No result") || strings.Contains(out, "No problems found") {
						t.Errorf("%s/%s %s %v: exit %d\n%s", ex, rel, name, args[:len(args)-1], code, out)
					}
				}
			}
		}
	}
}

// A build log or garbage passed as the argument is refused too.
func TestBadArguments(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "build.log")
	os.WriteFile(log, []byte(buildLog), 0o644)
	for _, p := range []string{log, filepath.Join(dir, "missing"), dir} {
		for _, args := range [][]string{{p}, {"-fail", p}} {
			if out, code := muxclash(t, args...); code != 3 || !strings.Contains(out, "No result") {
				t.Errorf("%v: exit %d\n%s", args, code, out)
			}
		}
	}
}

// run.sh builds the plugin copy outside any module; it must still use the
// Go 1.22 mux and return the real exit code.
func TestRunScript(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	cmd := exec.Command("sh", "plugin/scripts/run.sh", "-fail", "examples/shop")
	cmd.Dir = ".."
	out, err := cmd.CombinedOutput()
	if code := exitCode(err, t); code != 1 || !strings.Contains(string(out), "CONFLICT") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	cmd = exec.Command("sh", "plugin/scripts/run.sh", "-fail", "examples/healthy")
	cmd.Dir = ".."
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
