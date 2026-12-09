package main

import (
	"fmt"
	"go/token"
	"go/types"
	"net/http"
	"regexp"
	"sort"
	"strings"
)

const maxSummary = 5000

// summary returns every registration and mux join that runs when fi runs,
// including those in functions it calls, with the callee's parameters
// replaced by fi's arguments.
func (a *analyzer) summary(fi *fnInfo) []*item {
	switch fi.state {
	case 2:
		return fi.sum
	case 1:
		return nil // recursion: cut the cycle
	}
	fi.state = 1
	out := append([]*item{}, fi.items...)
	for _, cs := range fi.calls {
		for _, it := range a.summary(cs.callee) {
			if len(out) >= maxSummary {
				break
			}
			out = append(out, subst(it, cs))
		}
	}
	fi.state = 2
	fi.sum = out
	return out
}

func substRef(r muxRef, cs *callSite) muxRef {
	if r.kind == refParam && r.fn == cs.callee {
		if v, ok := cs.muxArgs[r.idx]; ok {
			return v
		}
		return muxRef{}
	}
	return r
}

func substStr(v strVal, cs *callSite) strVal {
	if !v.known || !v.hasParamOf(cs.callee) {
		return v
	}
	out := strVal{known: true, alts: [][]part{}}
	for _, alt := range v.alts {
		acc := strVal{known: true, alts: [][]part{{}}}
		for _, p := range alt {
			var next strVal
			if p.isParam && p.fn == cs.callee {
				arg, ok := cs.strArgs[p.idx]
				if !ok {
					return strVal{}
				}
				next = arg
			} else {
				next = strVal{known: true, alts: [][]part{{p}}}
			}
			acc = concat(acc, next)
			if !acc.known {
				return strVal{}
			}
		}
		out = union(out, acc)
		if !out.known {
			return strVal{}
		}
	}
	return out
}

func subst(it *item, cs *callSite) *item {
	n := *it
	if it.isUnion {
		n.a = substRef(it.a, cs)
		n.b = substRef(it.b, cs)
		return &n
	}
	n.mux = substRef(it.mux, cs)
	n.pat = substStr(it.pat, cs)
	if it.handler.isParam && it.handler.pfn == cs.callee {
		n.handler = cs.hArgs[it.handler.idx]
	}
	conds := append([]frame{}, cs.conds...)
	conds = append(conds, frame{text: "via " + cs.callee.name + "()", pos: cs.pos})
	n.conds = append(conds, it.conds...)
	return &n
}

// reg is a registration after all substitutions.
type reg struct {
	// site identifies the registration with the calls that led to it, so
	// a helper called twice gives two sites.
	site    string
	pattern string
	known   bool
	why     string // why the pattern is unknown
	pos     token.Pos
	group   any
	handler handlerVal
	conds   []frame
	pkg     *Package // package of the call
	root    *fnInfo  // function the registration was found from
}

type result struct {
	regs       []*reg
	unchecked  []*reg
	unknownMux []*reg
	groups     map[any][]*reg
	groupDesc  map[any]string
}

// materialize turns summaries into concrete registrations.
func (a *analyzer) materialize() *result {
	reach := a.reachable()
	// Registrations are taken from the functions nothing reachable calls.
	// A function with callers is covered by them, with the conditions and
	// arguments of each call.
	callers := map[*fnInfo]int{}
	for fi := range reach {
		for _, cs := range fi.calls {
			if cs.callee != fi {
				callers[cs.callee]++
			}
		}
	}
	uf := newUnionFind()
	type key struct {
		site    string
		mux     any
		pattern string
	}
	best := map[key]*reg{}
	var order []key
	res := &result{groups: map[any][]*reg{}, groupDesc: map[any]string{}}
	unknownSeen := map[token.Pos]bool{}

	resolve := func(r muxRef, fi *fnInfo) (any, bool) {
		switch r.kind {
		case refConcrete:
			return r.key, true
		case refParam:
			if r.fn == fi && callers[fi] == 0 {
				k := paramKey{fi, r.idx}
				a.keyDesc[k] = "the mux passed to " + fi.name + "() as " + fi.params[r.idx].Name()
				return k, true
			}
		}
		return nil, false
	}

	for _, fi := range a.fns {
		if !reach[fi] {
			continue
		}
		if (fi.lit != nil && !fi.callable) || callers[fi] > 0 {
			continue
		}
		for _, it := range a.summary(fi) {
			if it.isUnion {
				x, ok1 := resolve(it.a, fi)
				y, ok2 := resolve(it.b, fi)
				if ok1 && ok2 {
					uf.union(x, y)
				}
				continue
			}
			if it.mux.kind == refParam && it.mux.fn != fi {
				continue // an outer function supplies the mux
			}
			m, ok := resolve(it.mux, fi)
			var rs []*reg
			r := &reg{site: siteOf(it), pos: it.pos, handler: it.handler, conds: it.conds, pkg: it.pkg, root: fi}
			if vals, ok := it.pat.all(); ok {
				for _, v := range vals {
					c := *r
					c.pattern, c.known = v, true
					rs = append(rs, &c)
				}
			} else if p, ok := it.pat.single(); ok {
				r.pattern, r.known = p, true
				rs = append(rs, r)
			} else {
				rs = append(rs, r)
				r.pattern = a.text(it)
				switch {
				case it.pat.known && !it.pat.hasAnyParam():
					r.why = "has more than one possible value"
				case it.pat.hasAnyParam():
					r.why = "comes from a parameter of a function nothing in the code calls"
				default:
					r.why = "is built at run time"
				}
			}
			if !ok {
				if !unknownSeen[it.pos] {
					unknownSeen[it.pos] = true
					res.unknownMux = append(res.unknownMux, r)
				}
				continue
			}
			for _, r := range rs {
				r.group = m
				k := key{r.site, m, r.pattern}
				if old, ok := best[k]; ok {
					if len(r.conds) > len(old.conds) {
						best[k] = r
					}
					continue
				}
				best[k] = r
				order = append(order, k)
			}
		}
	}
	for _, k := range order {
		r := best[k]
		r.group = uf.find(r.group)
		if r.known {
			res.regs = append(res.regs, r)
			res.groups[r.group] = append(res.groups[r.group], r)
		} else {
			res.unchecked = append(res.unchecked, r)
		}
	}
	// Describe each group by its most recognizable member.
	for k, d := range a.keyDesc {
		root := uf.find(k)
		if old, ok := res.groupDesc[root]; !ok || descRank(d) < descRank(old) || (descRank(d) == descRank(old) && d < old) {
			res.groupDesc[root] = d
		}
	}
	return res
}

// siteOf is the registration's position with the call sites on the way,
// outermost last, so one helper call keeps one site however deep the chain
// was found from.
func siteOf(it *item) string {
	var b strings.Builder
	b.WriteString(itoa(int(it.pos)))
	for i := len(it.conds) - 1; i >= 0; i-- {
		if strings.HasPrefix(it.conds[i].text, "via ") {
			b.WriteString("<")
			b.WriteString(itoa(int(it.conds[i].pos)))
		}
	}
	return b.String()
}

func isGlobal(k any) bool {
	switch k := k.(type) {
	case defaultKey:
		return true
	case *types.Var:
		return !k.IsField() && k.Pkg() != nil && k.Parent() == k.Pkg().Scope()
	}
	return false
}

func descRank(d string) int {
	switch {
	case d == "http.DefaultServeMux":
		return 0
	case strings.HasPrefix(d, "package variable"):
		return 1
	case strings.HasPrefix(d, "field"):
		return 2
	case strings.HasPrefix(d, "variable"):
		return 3
	case strings.HasPrefix(d, "the mux passed"):
		return 4
	}
	return 5
}

func (a *analyzer) text(it *item) string {
	w := &walker{a: a, p: it.pkg}
	return w.text(it.patExpr)
}

// reachable returns the functions that can run: everything in the main
// module, every init function, and what they name.
func (a *analyzer) reachable() map[*fnInfo]bool {
	reach := map[*fnInfo]bool{}
	var queue []*fnInfo
	add := func(fi *fnInfo) {
		if !reach[fi] {
			reach[fi] = true
			queue = append(queue, fi)
		}
	}
	for _, fi := range a.fns {
		if fi.pkg.Main || fi.isInit {
			add(fi)
		}
	}
	for len(queue) > 0 {
		fi := queue[0]
		queue = queue[1:]
		for _, g := range fi.refs {
			add(g)
		}
		for _, cs := range fi.calls {
			add(cs.callee)
		}
	}
	return reach
}

type unionFind struct{ parent map[any]any }

func newUnionFind() *unionFind { return &unionFind{parent: map[any]any{}} }

func (u *unionFind) find(x any) any {
	for {
		p, ok := u.parent[x]
		if !ok || p == x {
			return x
		}
		if gp, ok := u.parent[p]; ok {
			u.parent[x] = gp
		}
		x = p
	}
}

func (u *unionFind) union(x, y any) {
	rx, ry := u.find(x), u.find(y)
	if rx == ry {
		return
	}
	// Keep http.DefaultServeMux as the root so its description wins.
	if _, ok := ry.(defaultKey); ok {
		u.parent[rx] = ry
		return
	}
	u.parent[ry] = rx
}

// Finding is one problem.
type Finding struct {
	Kind    string   `json:"kind"`
	Effect  string   `json:"effect"`
	File    string   `json:"file"`
	Line    int      `json:"line"`
	Pattern string   `json:"pattern"`
	Other   *Loc     `json:"other,omitempty"`
	Mux     string   `json:"mux,omitempty"`
	Binary  string   `json:"binary,omitempty"`
	Message string   `json:"message"`
	From    string   `json:"from,omitempty"`
	When    []string `json:"when,omitempty"`
}

// Loc is the other registration in a conflict.
type Loc struct {
	File    string `json:"file"`
	Line    int    `json:"line"`
	Pattern string `json:"pattern"`
	From    string `json:"from,omitempty"`
	// Package is set when the registration is in a dependency or the
	// standard library.
	Package string   `json:"package,omitempty"`
	When    []string `json:"when,omitempty"`
}

var errCond = regexp.MustCompile(`\berr\w*\b|\bok\b`)

var okHandler = http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})

// muxPanic registers the patterns on a fresh ServeMux and returns the panic
// message, if any. This is net/http's own parser and conflict check.
func muxPanic(patterns ...string) (msg string) {
	defer func() {
		if r := recover(); r != nil {
			msg = fmt.Sprint(r)
		}
	}()
	m := http.NewServeMux()
	for _, p := range patterns {
		m.Handle(p, okHandler)
	}
	return ""
}

// enhancedMuxWorks reports whether this build of muxclash has the Go 1.22
// ServeMux. It doesn't when GODEBUG=httpmuxgo121=1 is set.
func enhancedMuxWorks() bool {
	m := http.NewServeMux()
	m.Handle("GET /muxclash/{x}", okHandler)
	req, err := http.NewRequest("GET", "http://example.invalid/muxclash/1", nil)
	if err != nil {
		return false
	}
	_, pat := m.Handler(req)
	return pat == "GET /muxclash/{x}"
}

// explanation returns the part of net/http's conflict panic that says why
// the patterns conflict, without the "registered at" locations, which point
// into muxclash.
func explanation(msg string) string {
	if i := strings.Index(msg, ":\n"); i >= 0 {
		return strings.TrimSpace(msg[i+2:])
	}
	return msg
}

var httpMethods = map[string]bool{"GET": true, "HEAD": true, "POST": true, "PUT": true, "PATCH": true, "DELETE": true, "CONNECT": true, "OPTIONS": true, "TRACE": true}

// enhancedLooking reports whether a pattern uses Go 1.22 syntax: a method
// or a {wildcard}.
func enhancedLooking(p string) bool {
	if i := strings.IndexAny(p, " \t"); i > 0 && httpMethods[p[:i]] {
		return true
	}
	path := p
	if i := strings.Index(p, "/"); i >= 0 {
		path = p[i:]
	}
	return strings.Contains(path, "{") && strings.Contains(path, "}")
}

// wildcards returns the wildcard names in an enhanced pattern.
func wildcards(p string) map[string]bool {
	out := map[string]bool{}
	if i := strings.IndexAny(p, " \t"); i >= 0 {
		p = strings.TrimLeft(p[i:], " \t")
	}
	if i := strings.Index(p, "/"); i >= 0 {
		p = p[i:]
	}
	for _, seg := range strings.Split(p, "/") {
		if len(seg) >= 2 && seg[0] == '{' && seg[len(seg)-1] == '}' {
			name := strings.TrimSuffix(seg[1:len(seg)-1], "...")
			if name != "$" && name != "" {
				out[name] = true
			}
		}
	}
	return out
}

// exclusive reports whether two registrations sit in different branches of
// the same if or switch, so one pass can't run both.
func exclusive(x, y *reg) bool {
	for _, f := range x.conds {
		if f.node == nil {
			continue
		}
		for _, g := range y.conds {
			if g.node == f.node && g.branch != f.branch {
				return true
			}
		}
	}
	return false
}

func (a *analyzer) when(r *reg) []string {
	var out []string
	for _, f := range r.conds {
		// Early returns on errors are on every path that matters; they
		// only add noise.
		if f.early && errCond.MatchString(f.text) {
			continue
		}
		if a.prog.isMainPos(f.pos) {
			out = append(out, f.text+" ("+a.pos(f.pos)+")")
		} else {
			out = append(out, f.text)
		}
	}
	return out
}

func (a *analyzer) from(r *reg) string {
	if r.root == nil {
		return ""
	}
	name := r.root.name + "()"
	if r.root.lit != nil {
		name = r.root.name
	}
	if !r.root.pkg.Main {
		name += " in " + r.root.pkg.Path
	}
	return name
}

func (a *analyzer) loc(p token.Pos) (string, int) {
	ps := a.prog.Fset.Position(p)
	return relPath(ps.Filename), ps.Line
}

func before(a *analyzer, x, y *reg) bool {
	fx, lx := a.loc(x.pos)
	fy, ly := a.loc(y.pos)
	if fx != fy {
		return fx < fy
	}
	return lx < ly
}

// check finds problems among the registrations that one binary links. links
// is nil when there is no main package, and then everything counts.
func (a *analyzer) check(res *result, links map[*Package]bool, binary string) []Finding {
	in := func(r *reg) bool {
		if links == nil {
			return true
		}
		return links[r.pkg] && links[r.root.pkg]
	}
	var out []Finding
	invalid := map[*reg]bool{}

	for _, r := range res.regs {
		if !in(r) {
			continue
		}
		file, line := a.loc(r.pos)
		f := Finding{File: file, Line: line, Pattern: r.pattern, Mux: res.groupDesc[r.group], Binary: binary, From: a.from(r), When: a.when(r)}
		if r.handler.isNil {
			f.Kind, f.Effect = "INVALID", "panic"
			f.Message = "The handler is nil. net/http panics with \"http: nil handler\" when this runs."
			out = append(out, f)
			invalid[r] = true
			continue
		}
		if a.legacy {
			if r.pattern == "" {
				f.Kind, f.Effect = "INVALID", "panic"
				f.Message = "The pattern is empty. net/http panics with \"http: invalid pattern\" when this runs."
				out = append(out, f)
				invalid[r] = true
			} else if enhancedLooking(r.pattern) {
				f.Kind, f.Effect = "LEGACY", "route never matches"
				f.Message = "This binary uses the Go 1.21 ServeMux (GODEBUG httpmuxgo121=1, set by a go line below 1.22 or a godebug setting), which treats the method and {wildcards} as literal text, so requests never reach this handler and r.PathValue returns \"\"."
				out = append(out, f)
			}
			continue
		}
		if msg := muxPanic(r.pattern); msg != "" {
			f.Kind, f.Effect = "INVALID", "panic"
			f.Message = "net/http panics when this runs: " + msg
			out = append(out, f)
			invalid[r] = true
		}
	}

	conflictCache := map[[2]string]string{}
	for g, regs := range res.groups {
		var rs []*reg
		for _, r := range regs {
			if in(r) && !invalid[r] {
				rs = append(rs, r)
			}
		}
		sort.SliceStable(rs, func(i, j int) bool { return before(a, rs[i], rs[j]) })
		for i := 0; i < len(rs); i++ {
			for j := i + 1; j < len(rs); j++ {
				x, y := rs[i], rs[j]
				if x.site == y.site || exclusive(x, y) {
					continue
				}
				// The same statement and pattern through two call chains is
				// a double registration only on a mux that every call
				// shares. A struct field or a local variable usually holds a
				// new mux each time.
				if x.pos == y.pos && x.pattern == y.pattern && !isGlobal(g) {
					continue
				}
				var msg string
				if a.legacy {
					if x.pattern == y.pattern {
						msg = "http: multiple registrations for " + x.pattern
					}
				} else {
					k := [2]string{x.pattern, y.pattern}
					m, ok := conflictCache[k]
					if !ok {
						m = muxPanic(x.pattern, y.pattern)
						conflictCache[k] = m
					}
					if m != "" {
						msg = explanation(m)
					}
				}
				if msg == "" {
					continue
				}
				// Report at a registration in the module when one is.
				if !a.prog.isMainPos(y.pos) && a.prog.isMainPos(x.pos) {
					x, y = y, x
				}
				file, line := a.loc(y.pos)
				ofile, oline := a.loc(x.pos)
				other := &Loc{File: ofile, Line: oline, Pattern: x.pattern, From: a.from(x), When: a.when(x)}
				if !a.prog.isMainPos(x.pos) {
					other.Package = x.pkg.Path
				}
				out = append(out, Finding{
					Kind: "CONFLICT", Effect: "panic", File: file, Line: line, Pattern: y.pattern,
					From:    a.from(y),
					Other:   other,
					Mux:     res.groupDesc[g],
					Binary:  binary,
					Message: msg,
					When:    a.when(y),
				})
			}
		}
	}

	if !a.legacy {
		out = append(out, a.checkPathValues(res, in)...)
	}
	return out
}

func (a *analyzer) checkPathValues(res *result, in func(*reg) bool) []Finding {
	byHandler := map[*fnInfo][]*reg{}
	var order []*fnInfo
	bad := map[*fnInfo]bool{}
	for _, r := range append(append([]*reg{}, res.regs...), res.unchecked...) {
		if !in(r) || r.handler.fn == nil {
			continue
		}
		fi := r.handler.fn
		if _, ok := byHandler[fi]; !ok {
			order = append(order, fi)
		}
		byHandler[fi] = append(byHandler[fi], r)
		if !r.known {
			bad[fi] = true
		}
	}
	var out []Finding
	for _, fi := range order {
		if bad[fi] {
			continue
		}
		names := map[string]bool{}
		var pats []string
		for _, r := range byHandler[fi] {
			for n := range wildcards(r.pattern) {
				names[n] = true
			}
			pats = append(pats, fmt.Sprintf("%q", r.pattern))
		}
		for _, pv := range a.pathValues(fi) {
			if names[pv.name] {
				continue
			}
			file, line := a.loc(pv.pos)
			msg := fmt.Sprintf("r.PathValue(%q) reads a wildcard that no pattern for this handler has, so it always returns \"\". The handler is registered with %s.", pv.name, strings.Join(dedupe(sortedCopy(pats)), ", "))
			if len(names) > 0 {
				msg += " Wildcards there: " + strings.Join(sortedKeys(names), ", ") + "."
			}
			out = append(out, Finding{Kind: "PATHVALUE", Effect: "always empty", File: file, Line: line, Pattern: byHandler[fi][0].pattern, Message: msg})
		}
	}
	return out
}

func sortedCopy(xs []string) []string {
	out := append([]string{}, xs...)
	sort.Strings(out)
	return out
}

func sortedKeys(m map[string]bool) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
