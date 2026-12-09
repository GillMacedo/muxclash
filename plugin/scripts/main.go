//go:debug httpmuxgo121=0

// Command muxclash reads a Go module's source and reports net/http ServeMux
// registrations that panic at startup (conflicting or invalid patterns),
// routes that the Go 1.21 mux treats as literal text, and r.PathValue calls
// that name a wildcard the route doesn't have.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const version = "0.1.0"

const (
	exitOK        = 0
	exitFindings  = 1
	exitUsage     = 2
	exitUntrusted = 3
)

type report struct {
	Version       string    `json:"version"`
	Dirs          []string  `json:"dirs"`
	Packages      int       `json:"packages"`
	Binaries      []string  `json:"binaries"`
	Registrations int       `json:"registrations"`
	Checked       int       `json:"checked"`
	Muxes         int       `json:"muxes"`
	Findings      []Finding `json:"findings"`
	Notes         []string  `json:"notes"`
	Untrusted     []string  `json:"untrusted,omitempty"`
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("muxclash", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fail := fs.Bool("fail", false, "exit 1 when there are findings")
	asJSON := fs.Bool("json", false, "print JSON")
	showVersion := fs.Bool("version", false, "print the version")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: muxclash [-fail] [-json] [DIR ...]")
		fmt.Fprintln(stderr, "Checks the Go packages under each DIR (default .) for net/http ServeMux registrations that panic at startup.")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if *showVersion {
		fmt.Fprintln(stdout, "muxclash", version)
		return exitOK
	}
	dirs := fs.Args()
	if len(dirs) == 0 {
		dirs = []string{"."}
	}
	rep := &report{Version: version, Findings: []Finding{}, Notes: []string{}}
	untrusted := func(reasons []string) int {
		rep.Untrusted = reasons
		if *asJSON {
			writeJSON(stdout, rep)
		} else {
			fmt.Fprintf(stdout, "muxclash: can't check %s. No result:\n", quoteAll(rep.Dirs))
			for _, r := range reasons {
				fmt.Fprintf(stdout, "  %s\n", r)
			}
		}
		return exitUntrusted
	}
	if !enhancedMuxWorks() {
		rep.Dirs = dirs
		return untrusted([]string{"this muxclash build runs the Go 1.21 ServeMux (is GODEBUG=httpmuxgo121=1 set?), so it can't use net/http to check patterns"})
	}
	for i, d := range dirs {
		d = strings.TrimSuffix(d, "/...")
		if d == "" || d == "." || d == "./" {
			d = "."
		}
		if strings.HasSuffix(d, ".go") {
			if st, err := os.Stat(d); err == nil && !st.IsDir() {
				d = filepath.Dir(d)
			}
		}
		dirs[i] = d
	}
	rep.Dirs = dirs

	for _, d := range dirs {
		prog, err := Load(d)
		if err != nil {
			return untrusted([]string{err.Error()})
		}
		if len(prog.Untrusted) > 0 {
			return untrusted(prog.Untrusted)
		}
		if reasons := checkProgram(prog, rep); len(reasons) > 0 {
			return untrusted(reasons)
		}
	}
	if *asJSON {
		writeJSON(stdout, rep)
	} else {
		printText(stdout, rep)
	}
	if *fail && len(rep.Findings) > 0 {
		return exitFindings
	}
	return exitOK
}

// binaryMode returns whether a main package runs the Go 1.21 mux.
func binaryLegacy(p *Package) bool {
	return strings.Contains(","+p.list.DefaultGODEBUG+",", ",httpmuxgo121=1,")
}

func moduleLegacy(m *listModule) bool {
	if m == nil || m.GoVersion == "" {
		return false
	}
	return versionLess(m.GoVersion, "1.22")
}

// versionLess compares Go versions such as 1.21, 1.21.3 and 1.22rc1.
func versionLess(a, b string) bool {
	pa, pb := versionParts(a), versionParts(b)
	for i := 0; i < 3; i++ {
		if pa[i] != pb[i] {
			return pa[i] < pb[i]
		}
	}
	return false
}

func versionParts(v string) [3]int {
	var out [3]int
	for i, s := range strings.SplitN(v, ".", 3) {
		n := 0
		for _, c := range s {
			if c < '0' || c > '9' {
				break
			}
			n = n*10 + int(c-'0')
		}
		out[i] = n
	}
	return out
}

func checkProgram(prog *Program, rep *report) []string {
	for _, p := range prog.Pkgs {
		if p.Main {
			rep.Packages++
		}
	}
	type target struct {
		name   string
		links  map[*Package]bool
		legacy bool
	}
	var targets []target
	for _, b := range prog.Binaries {
		links := map[*Package]bool{b: true}
		for _, d := range b.list.Deps {
			if p := prog.ByPath[d]; p != nil {
				links[p] = true
			}
		}
		targets = append(targets, target{name: b.Path, links: links, legacy: binaryLegacy(b)})
		rep.Binaries = append(rep.Binaries, b.Path)
	}
	if len(targets) == 0 {
		targets = append(targets, target{legacy: moduleLegacy(prog.Module)})
	}

	analyses := map[bool]*analyzer{}
	results := map[bool]*result{}
	for _, t := range targets {
		if analyses[t.legacy] != nil {
			continue
		}
		a := newAnalyzer(prog, t.legacy)
		a.collect()
		a.walkAll()
		analyses[t.legacy] = a
		results[t.legacy] = a.materialize()
	}

	// Count with the first analysis; both see the same calls.
	a0 := analyses[targets[0].legacy]
	r0 := results[targets[0].legacy]
	total := len(r0.regs) + len(r0.unchecked) + len(r0.unknownMux)
	if total == 0 {
		return []string{"found no http.Handle, http.HandleFunc or ServeMux.Handle/HandleFunc call in code that can run, so nothing was checked"}
	}
	if len(r0.regs) == 0 {
		return []string{fmt.Sprintf("found %d ServeMux registrations but could read none of their patterns or muxes, so nothing was checked", total)}
	}
	rep.Registrations += total
	rep.Checked += len(r0.regs)
	rep.Muxes += len(r0.groups)

	seen := map[string]bool{}
	for _, t := range targets {
		a := analyses[t.legacy]
		res := results[t.legacy]
		for _, f := range a.check(res, t.links, t.name) {
			k := f.Kind + "|" + f.File + ":" + itoa(f.Line) + "|" + f.Pattern
			if f.Other != nil {
				k += "|" + f.Other.File + ":" + itoa(f.Other.Line)
			}
			if seen[k] {
				continue
			}
			seen[k] = true
			if len(targets) == 1 {
				f.Binary = ""
			}
			rep.Findings = append(rep.Findings, f)
		}
	}
	sort.SliceStable(rep.Findings, func(i, j int) bool {
		x, y := rep.Findings[i], rep.Findings[j]
		if x.File != y.File {
			return x.File < y.File
		}
		return x.Line < y.Line
	})

	for _, r := range r0.unchecked {
		rep.addNote(fmt.Sprintf("%s: pattern %s %s, so it wasn't checked", a0.pos(r.pos), r.pattern, r.why))
	}
	for _, r := range r0.unknownMux {
		rep.addNote(fmt.Sprintf("%s: registration on a mux muxclash can't follow (from an interface, a map or a function it can't see), so it wasn't checked", a0.pos(r.pos)))
	}
	seenU := map[string]bool{}
	for _, u := range a0.unfollowed {
		if !prog.isMainPos(u.pos) {
			continue
		}
		s := fmt.Sprintf("%s: a ServeMux is passed to %s; routes added there aren't checked", a0.pos(u.pos), u.what)
		if u.iface {
			s = fmt.Sprintf("%s: a route is registered through %s, which muxclash can't follow, so it wasn't checked", a0.pos(u.pos), u.what)
		}
		if !seenU[s] {
			seenU[s] = true
			rep.Notes = append(rep.Notes, s)
		}
	}
	return nil
}

func writeJSON(w io.Writer, rep *report) {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.Encode(rep)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

func printText(w io.Writer, rep *report) {
	head := fmt.Sprintf("muxclash: %s, %s. Found %s on %s; checked %d.",
		plural(rep.Packages, "package in the module", "packages in the module"),
		plural(len(rep.Binaries), "main package", "main packages"),
		plural(rep.Registrations, "route registration", "route registrations"),
		plural(rep.Muxes, "mux", "muxes"),
		rep.Checked)
	if len(rep.Findings) == 0 {
		head += " No problems found."
	} else {
		head += " " + plural(len(rep.Findings), "problem.", "problems.")
	}
	fmt.Fprintln(w, wrap(head, 80, ""))
	for _, f := range rep.Findings {
		fmt.Fprintln(w)
		fmt.Fprintf(w, "%s  %s:%d  %q\n", f.Kind, f.File, f.Line, f.Pattern)
		var b strings.Builder
		if f.Other != nil {
			where := fmt.Sprintf("at %s:%d", f.Other.File, f.Other.Line)
			if f.Other.Package != "" {
				where = "from " + f.Other.From
			}
			fmt.Fprintf(&b, "Conflicts with %q %s, on %s. net/http panics when the second of the two is registered: %s.", f.Other.Pattern, where, f.Mux, strings.TrimSuffix(f.Message, "."))
		} else {
			b.WriteString(f.Message)
		}
		if f.Binary != "" {
			fmt.Fprintf(&b, " Binary: %s.", f.Binary)
		}
		fmt.Fprintln(w, wrap(b.String(), 80, "  "))
		if f.Kind == "CONFLICT" {
			writePath(w, "This one", f.From, f.When)
			if f.Other.Package == "" {
				writePath(w, "The other", f.Other.From, f.Other.When)
			} else if len(f.Other.When) > 0 {
				writePath(w, "The other", f.Other.From, f.Other.When)
			}
		} else if f.From != "" {
			writePath(w, "It", f.From, f.When)
		}
	}
	if len(rep.Notes) > 0 {
		fmt.Fprintln(w)
		for _, n := range rep.Notes {
			fmt.Fprintln(w, strings.TrimPrefix(wrap("NOTE  "+n, 80, "  "), "  "))
		}
	}
}

// writePath prints where a registration runs from and the conditions and
// calls on the way.
func writePath(w io.Writer, who, from string, when []string) {
	line := fmt.Sprintf("%s runs from %s", who, from)
	if len(when) == 0 {
		line += ", every time."
	} else {
		line += ", " + strings.Join(when, ", ") + "."
	}
	fmt.Fprintln(w, wrap(line, 80, "  "))
}

// wrap breaks text into lines of at most width characters.
func wrap(s string, width int, indent string) string {
	words := strings.Fields(s)
	var lines []string
	line := indent
	for _, word := range words {
		if len(line) > len(indent) && len(line)+1+len(word) > width {
			lines = append(lines, line)
			line = indent
		}
		if len(line) > len(indent) {
			line += " "
		}
		line += word
	}
	if len(line) > len(indent) {
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func quoteAll(xs []string) string {
	var out []string
	for _, x := range xs {
		out = append(out, fmt.Sprintf("%q", x))
	}
	return strings.Join(out, ", ")
}

func (r *report) addNote(n string) {
	for _, m := range r.Notes {
		if m == n {
			return
		}
	}
	r.Notes = append(r.Notes, n)
}
