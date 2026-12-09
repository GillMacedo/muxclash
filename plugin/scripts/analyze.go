package main

import (
	"bytes"
	"go/ast"
	"go/constant"
	"go/printer"
	"go/token"
	"go/types"
	"strings"
)

// A muxRef says which ServeMux a registration goes to. A concrete ref names
// a group key: a variable, a struct field, a NewServeMux call, a function's
// result, or http.DefaultServeMux. A param ref is a *http.ServeMux parameter
// of a function; it is replaced by the caller's argument at each call site.
type muxRef struct {
	kind refKind
	key  any
	fn   *fnInfo
	idx  int
}

type refKind int

const (
	refUnknown refKind = iota
	refConcrete
	refParam
)

type defaultKey struct{}
type resultKey struct{ fn *fnInfo }
type paramKey struct {
	fn  *fnInfo
	idx int
}

// part is one piece of a pattern string: a constant or a string parameter.
type part struct {
	s       string
	isParam bool
	fn      *fnInfo
	idx     int
}

// strVal is what muxclash knows about a string expression: unknown, or a
// short list of alternatives, each a sequence of parts.
type strVal struct {
	known bool
	alts  [][]part
	// each is set when every alternative happens, one per iteration of a
	// loop over a list of constant strings. Otherwise only one does.
	each bool
}

const maxAlts = 16

func constStr(s string) strVal { return strVal{known: true, alts: [][]part{{{s: s}}}} }

func concat(a, b strVal) strVal {
	if !a.known || !b.known || len(a.alts)*len(b.alts) > maxAlts {
		return strVal{}
	}
	if len(a.alts) > 1 && len(b.alts) > 1 && a.each != b.each {
		return strVal{}
	}
	var out [][]part
	for _, x := range a.alts {
		for _, y := range b.alts {
			out = append(out, append(append([]part{}, x...), y...))
		}
	}
	return strVal{known: true, alts: out, each: a.each || b.each}
}

func union(a, b strVal) strVal {
	if !a.known || !b.known {
		return strVal{}
	}
	out := append([][]part{}, a.alts...)
	for _, y := range b.alts {
		dup := false
		for _, x := range out {
			if partsEqual(x, y) {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, y)
		}
	}
	if len(out) > maxAlts {
		return strVal{}
	}
	return strVal{known: true, alts: out}
}

func partsEqual(a, b []part) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// all returns every value of a loop over constant strings.
func (v strVal) all() ([]string, bool) {
	if !v.known || !v.each {
		return nil, false
	}
	var out []string
	for _, alt := range v.alts {
		s, ok := strVal{known: true, alts: [][]part{alt}}.single()
		if !ok {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

// single returns the value when it is one constant string.
func (v strVal) single() (string, bool) {
	if !v.known || len(v.alts) != 1 {
		return "", false
	}
	var b strings.Builder
	for _, p := range v.alts[0] {
		if p.isParam {
			return "", false
		}
		b.WriteString(p.s)
	}
	return b.String(), true
}

func (v strVal) hasParamOf(fn *fnInfo) bool {
	for _, alt := range v.alts {
		for _, p := range alt {
			if p.isParam && p.fn == fn {
				return true
			}
		}
	}
	return false
}

func (v strVal) hasAnyParam() bool {
	for _, alt := range v.alts {
		for _, p := range alt {
			if p.isParam {
				return true
			}
		}
	}
	return false
}

// handlerVal says which function handles a route, when muxclash can tell.
type handlerVal struct {
	fn      *fnInfo
	isParam bool
	pfn     *fnInfo
	idx     int
	isNil   bool
	wrapped bool // reached through a middleware call
}

// frame is one condition or call a registration sits under. Frames with the
// same node and different branches can't both run in one pass.
type frame struct {
	text   string
	pos    token.Pos
	node   ast.Node
	branch int
	// early marks the "rest of the block" after `if cond { return }`.
	early bool
}

// item is a registration, or a statement that makes two muxes the same.
type item struct {
	isUnion bool
	a, b    muxRef

	mux     muxRef
	pat     strVal
	patExpr ast.Expr
	handler handlerVal
	pos     token.Pos
	pkg     *Package
	conds   []frame
}

type callSite struct {
	callee  *fnInfo
	pos     token.Pos
	conds   []frame
	muxArgs map[int]muxRef
	strArgs map[int]strVal
	hArgs   map[int]handlerVal
}

type fnInfo struct {
	obj    *types.Func
	decl   *ast.FuncDecl
	lit    *ast.FuncLit
	parent *fnInfo
	pkg    *Package
	name   string
	params []*types.Var
	body   *ast.BlockStmt
	isInit bool

	callable bool // a func literal stored in a local variable and called through it
	items    []*item
	calls    []*callSite
	refs     []*fnInfo
	callers  int

	state int
	sum   []*item

	pathValues []pathValueUse
	pvDone     bool
}

type pathValueUse struct {
	name string
	pos  token.Pos
}

type paramPos struct {
	fn  *fnInfo
	idx int
}

// unfollowed is a place where a mux leaves code muxclash can follow.
type unfollowed struct {
	pos   token.Pos
	what  string
	iface bool
}

type analyzer struct {
	prog   *Program
	legacy bool

	httpPkg         *types.Package
	handleFn        *types.Func
	handleFuncFn    *types.Func
	muxHandle       *types.Func
	muxHandleFunc   *types.Func
	newServeMux     *types.Func
	defaultServeMux *types.Var
	pathValue       *types.Func
	muxType         types.Type
	handlerFuncType types.Type

	fns      []*fnInfo
	byObj    map[*types.Func]*fnInfo
	byLit    map[*ast.FuncLit]*fnInfo
	litByVar map[*types.Var]*fnInfo
	paramOf  map[*types.Var]paramPos
	keyDesc  map[any]string

	unfollowed []unfollowed
}

func newAnalyzer(prog *Program, legacy bool) *analyzer {
	a := &analyzer{
		prog:     prog,
		legacy:   legacy,
		byObj:    map[*types.Func]*fnInfo{},
		byLit:    map[*ast.FuncLit]*fnInfo{},
		litByVar: map[*types.Var]*fnInfo{},
		paramOf:  map[*types.Var]paramPos{},
		keyDesc:  map[any]string{},
	}
	hp := prog.ByPath["net/http"]
	a.httpPkg = hp.Types
	sc := hp.Types.Scope()
	a.handleFn, _ = sc.Lookup("Handle").(*types.Func)
	a.handleFuncFn, _ = sc.Lookup("HandleFunc").(*types.Func)
	a.newServeMux, _ = sc.Lookup("NewServeMux").(*types.Func)
	a.defaultServeMux, _ = sc.Lookup("DefaultServeMux").(*types.Var)
	if tn, ok := sc.Lookup("ServeMux").(*types.TypeName); ok {
		a.muxType = tn.Type()
		ms := types.NewMethodSet(types.NewPointer(tn.Type()))
		for i := 0; i < ms.Len(); i++ {
			f := ms.At(i).Obj().(*types.Func)
			switch f.Name() {
			case "Handle":
				a.muxHandle = f
			case "HandleFunc":
				a.muxHandleFunc = f
			}
		}
	}
	if tn, ok := sc.Lookup("Request").(*types.TypeName); ok {
		ms := types.NewMethodSet(types.NewPointer(tn.Type()))
		if sel := ms.Lookup(hp.Types, "PathValue"); sel != nil {
			a.pathValue = sel.Obj().(*types.Func)
		}
	}
	if tn, ok := sc.Lookup("HandlerFunc").(*types.TypeName); ok {
		a.handlerFuncType = tn.Type()
	}
	a.keyDesc[defaultKey{}] = "http.DefaultServeMux"
	return a
}

func unparen(e ast.Expr) ast.Expr {
	for {
		p, ok := e.(*ast.ParenExpr)
		if !ok {
			return e
		}
		e = p.X
	}
}

func origin(f *types.Func) *types.Func {
	if f == nil {
		return nil
	}
	return f.Origin()
}

func (a *analyzer) isMuxType(t types.Type) bool {
	if t == nil || a.muxType == nil {
		return false
	}
	t = types.Unalias(t)
	if p, ok := t.(*types.Pointer); ok {
		t = types.Unalias(p.Elem())
	}
	return types.Identical(t, a.muxType)
}

// canRegister reports whether a parameter of type t could be used to add
// routes: a ServeMux, or an interface with a Handle or HandleFunc method.
func (a *analyzer) canRegister(t types.Type) bool {
	if a.isMuxType(t) {
		return true
	}
	it, ok := t.Underlying().(*types.Interface)
	if !ok {
		return false
	}
	for i := 0; i < it.NumMethods(); i++ {
		if n := it.Method(i).Name(); n == "Handle" || n == "HandleFunc" {
			return true
		}
	}
	return false
}

func isStringType(t types.Type) bool {
	if t == nil {
		return false
	}
	b, ok := t.Underlying().(*types.Basic)
	return ok && b.Info()&types.IsString != 0
}

func (a *analyzer) isHandlerType(t types.Type) bool {
	if t == nil {
		return false
	}
	if _, ok := t.Underlying().(*types.Signature); ok {
		return true
	}
	if _, ok := t.Underlying().(*types.Interface); ok {
		return true
	}
	return false
}

// collect creates an fnInfo for every function and func literal in packages
// that depend on net/http, and finds func literals stored in a local
// variable that is assigned once.
func (a *analyzer) collect() {
	for _, p := range a.prog.Pkgs {
		if !p.Full || p.Info == nil {
			continue
		}
		for _, f := range p.Files {
			for _, d := range f.Decls {
				fd, ok := d.(*ast.FuncDecl)
				if !ok || fd.Body == nil {
					continue
				}
				obj, _ := p.Info.Defs[fd.Name].(*types.Func)
				if obj == nil {
					continue
				}
				fi := &fnInfo{obj: obj, decl: fd, pkg: p, body: fd.Body, name: funcName(obj)}
				fi.isInit = fd.Recv == nil && fd.Name.Name == "init"
				sig := obj.Type().(*types.Signature)
				for i := 0; i < sig.Params().Len(); i++ {
					fi.params = append(fi.params, sig.Params().At(i))
					a.paramOf[sig.Params().At(i)] = paramPos{fi, i}
				}
				a.fns = append(a.fns, fi)
				if !fi.isInit {
					a.byObj[obj] = fi
				}
				a.collectLits(fi, fd.Body)
			}
		}
	}
}

func (a *analyzer) collectLits(parent *fnInfo, body ast.Node) {
	p := parent.pkg
	assigns := map[*types.Var]int{}
	litOf := map[*types.Var]*ast.FuncLit{}
	ast.Inspect(body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			fi := &fnInfo{lit: n, parent: parent, pkg: p, body: n.Body, name: parent.name + " (func literal)"}
			if sig, ok := p.Info.TypeOf(n).(*types.Signature); ok {
				for i := 0; i < sig.Params().Len(); i++ {
					fi.params = append(fi.params, sig.Params().At(i))
					a.paramOf[sig.Params().At(i)] = paramPos{fi, i}
				}
			}
			a.byLit[n] = fi
			a.fns = append(a.fns, fi)
		case *ast.AssignStmt:
			for i, l := range n.Lhs {
				id, ok := unparen(l).(*ast.Ident)
				if !ok {
					continue
				}
				v := identVar(p.Info, id)
				if v == nil {
					continue
				}
				assigns[v]++
				if len(n.Lhs) == len(n.Rhs) {
					if lit, ok := unparen(n.Rhs[i]).(*ast.FuncLit); ok {
						litOf[v] = lit
					}
				}
			}
		case *ast.ValueSpec:
			for i, id := range n.Names {
				v := identVar(p.Info, id)
				if v == nil {
					continue
				}
				if i < len(n.Values) {
					assigns[v]++
					if lit, ok := unparen(n.Values[i]).(*ast.FuncLit); ok {
						litOf[v] = lit
					}
				}
			}
		case *ast.UnaryExpr:
			// &f lets the variable change behind our back.
			if n.Op == token.AND {
				if id, ok := unparen(n.X).(*ast.Ident); ok {
					if v := identVar(p.Info, id); v != nil {
						assigns[v] += 2
					}
				}
			}
		}
		return true
	})
	for v, lit := range litOf {
		if assigns[v] == 1 {
			if fi := a.byLit[lit]; fi != nil {
				fi.callable = true
				fi.name = v.Name()
				a.litByVar[v] = fi
			}
		}
	}
}

func identVar(info *types.Info, id *ast.Ident) *types.Var {
	if obj, ok := info.Defs[id].(*types.Var); ok {
		return obj
	}
	if obj, ok := info.Uses[id].(*types.Var); ok {
		return obj
	}
	return nil
}

func funcName(f *types.Func) string {
	sig, _ := f.Type().(*types.Signature)
	if sig != nil && sig.Recv() != nil {
		t := sig.Recv().Type()
		if p, ok := t.(*types.Pointer); ok {
			t = p.Elem()
		}
		if n, ok := types.Unalias(t).(*types.Named); ok {
			return n.Obj().Name() + "." + f.Name()
		}
	}
	return f.Name()
}

// walk analyzes every function body.
func (a *analyzer) walkAll() {
	for _, fi := range a.fns {
		if fi.lit != nil && !fi.callable {
			continue // walked inline as part of its parent
		}
		w := &walker{a: a, fn: fi, p: fi.pkg, env: map[*types.Var]strVal{}, menv: map[*types.Var]muxRef{}}
		w.stmts(fi.body.List)
		// Every function a body names is reachable from it.
		ast.Inspect(fi.body, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.Ident:
				if f, ok := fi.pkg.Info.Uses[n].(*types.Func); ok {
					if g := a.byObj[origin(f)]; g != nil {
						fi.refs = append(fi.refs, g)
					}
				}
				if v, ok := fi.pkg.Info.Uses[n].(*types.Var); ok {
					if g := a.litByVar[v]; g != nil {
						fi.refs = append(fi.refs, g)
					}
				}
			case *ast.FuncLit:
				if g := a.byLit[n]; g != nil && g.callable {
					fi.refs = append(fi.refs, g)
				}
			}
			return true
		})
	}
}

type walker struct {
	a     *analyzer
	fn    *fnInfo
	p     *Package
	conds []frame
	env   map[*types.Var]strVal
	menv  map[*types.Var]muxRef
}

func (w *walker) info() *types.Info { return w.p.Info }

func (w *walker) push(f frame) func() {
	w.conds = append(w.conds, f)
	n := len(w.conds) - 1
	return func() { w.conds = w.conds[:n] }
}

func (w *walker) snapshot() (map[*types.Var]strVal, map[*types.Var]muxRef) {
	e := make(map[*types.Var]strVal, len(w.env))
	for k, v := range w.env {
		e[k] = v
	}
	m := make(map[*types.Var]muxRef, len(w.menv))
	for k, v := range w.menv {
		m[k] = v
	}
	return e, m
}

func (w *walker) restore(e map[*types.Var]strVal, m map[*types.Var]muxRef) {
	w.env, w.menv = e, m
}

// merge combines the states at the end of several branches.
func (w *walker) merge(states [][2]any) {
	if len(states) == 0 {
		return
	}
	env := map[*types.Var]strVal{}
	menv := map[*types.Var]muxRef{}
	first := states[0]
	for k, v := range first[0].(map[*types.Var]strVal) {
		env[k] = v
	}
	for k, v := range first[1].(map[*types.Var]muxRef) {
		menv[k] = v
	}
	for _, st := range states[1:] {
		e := st[0].(map[*types.Var]strVal)
		m := st[1].(map[*types.Var]muxRef)
		for k, v := range env {
			if o, ok := e[k]; ok {
				env[k] = union(v, o)
			} else {
				env[k] = strVal{}
			}
		}
		for k := range e {
			if _, ok := env[k]; !ok {
				env[k] = strVal{}
			}
		}
		for k, v := range menv {
			o, ok := m[k]
			if !ok {
				delete(menv, k)
				continue
			}
			if o != v {
				if v.kind == refConcrete && o.kind == refConcrete {
					w.fn.items = append(w.fn.items, &item{isUnion: true, a: v, b: o, pkg: w.p})
				} else {
					delete(menv, k)
				}
			}
		}
	}
	w.env, w.menv = env, menv
}

func state(e map[*types.Var]strVal, m map[*types.Var]muxRef) [2]any { return [2]any{e, m} }

func terminates(b *ast.BlockStmt) bool {
	if b == nil || len(b.List) == 0 {
		return false
	}
	switch s := b.List[len(b.List)-1].(type) {
	case *ast.ReturnStmt:
		return true
	case *ast.BranchStmt:
		return s.Tok == token.CONTINUE || s.Tok == token.BREAK || s.Tok == token.GOTO
	case *ast.ExprStmt:
		if c, ok := s.X.(*ast.CallExpr); ok {
			if id, ok := c.Fun.(*ast.Ident); ok && id.Name == "panic" {
				return true
			}
		}
	}
	return false
}

func (w *walker) stmts(list []ast.Stmt) {
	pops := 0
	for _, s := range list {
		w.stmt(s)
		// After `if cond { ...; return }` with no else, the rest of the
		// block runs only when cond is false.
		if is, ok := s.(*ast.IfStmt); ok && is.Else == nil && terminates(is.Body) {
			if _, isDebug := w.godebugCond(is.Cond); !isDebug {
				w.conds = append(w.conds, frame{text: "not (" + w.text(is.Cond) + ")", pos: is.Pos(), node: is, branch: 1, early: true})
				pops++
			}
		}
	}
	w.conds = w.conds[:len(w.conds)-pops]
}

func (w *walker) stmt(s ast.Stmt) {
	switch s := s.(type) {
	case *ast.BlockStmt:
		w.stmts(s.List)
	case *ast.LabeledStmt:
		w.stmt(s.Stmt)
	case *ast.ExprStmt:
		w.expr(s.X)
	case *ast.SendStmt:
		w.expr(s.Chan)
		w.expr(s.Value)
	case *ast.IncDecStmt:
		w.expr(s.X)
	case *ast.AssignStmt:
		w.assign(s.Lhs, s.Rhs, s.Tok)
	case *ast.DeclStmt:
		if gd, ok := s.Decl.(*ast.GenDecl); ok && gd.Tok == token.VAR {
			for _, sp := range gd.Specs {
				vs := sp.(*ast.ValueSpec)
				if len(vs.Values) > 0 {
					lhs := make([]ast.Expr, len(vs.Names))
					for i, n := range vs.Names {
						lhs[i] = n
					}
					w.assign(lhs, vs.Values, token.DEFINE)
				}
			}
		}
	case *ast.GoStmt:
		defer w.push(frame{text: "in a goroutine", pos: s.Pos()})()
		w.expr(s.Call)
	case *ast.DeferStmt:
		defer w.push(frame{text: "deferred", pos: s.Pos()})()
		w.expr(s.Call)
	case *ast.ReturnStmt:
		for _, r := range s.Results {
			w.expr(r)
		}
		w.returns(s)
	case *ast.IfStmt:
		if s.Init != nil {
			w.stmt(s.Init)
		}
		if b, ok := w.godebugCond(s.Cond); ok {
			if b {
				w.stmts(s.Body.List)
			} else if s.Else != nil {
				w.stmt(s.Else)
			}
			return
		}
		w.expr(s.Cond)
		cond := w.text(s.Cond)
		e0, m0 := w.snapshot()
		pop := w.push(frame{text: "if " + cond, pos: s.Pos(), node: s, branch: 0})
		w.stmts(s.Body.List)
		pop()
		thenState := state(w.env, w.menv)
		if terminates(s.Body) {
			thenState = state(e0, m0)
		}
		w.restore(e0, m0)
		e0, m0 = w.snapshot()
		if s.Else != nil {
			pop := w.push(frame{text: "not (" + cond + ")", pos: s.Pos(), node: s, branch: 1})
			w.stmt(s.Else)
			pop()
		}
		w.merge([][2]any{thenState, state(w.env, w.menv)})
	case *ast.SwitchStmt:
		if s.Init != nil {
			w.stmt(s.Init)
		}
		tag := ""
		if s.Tag != nil {
			w.expr(s.Tag)
			tag = w.text(s.Tag) + " "
		}
		w.clauses(s, s.Body, "switch "+tag)
	case *ast.TypeSwitchStmt:
		if s.Init != nil {
			w.stmt(s.Init)
		}
		w.clauses(s, s.Body, "type switch ")
	case *ast.SelectStmt:
		w.clauses(s, s.Body, "select ")
	case *ast.ForStmt:
		if s.Init != nil {
			w.stmt(s.Init)
		}
		if s.Cond != nil {
			w.expr(s.Cond)
		}
		e0, m0 := w.snapshot()
		pop := w.push(frame{text: "in a loop", pos: s.Pos()})
		w.stmts(s.Body.List)
		if s.Post != nil {
			w.stmt(s.Post)
		}
		pop()
		w.merge([][2]any{state(e0, m0), state(w.env, w.menv)})
	case *ast.RangeStmt:
		w.expr(s.X)
		e0, m0 := w.snapshot()
		pop := w.push(frame{text: "in a loop over " + w.text(s.X), pos: s.Pos()})
		if s.Key != nil {
			w.forget(s.Key)
		}
		if s.Value != nil {
			w.forget(s.Value)
			if vals, ok := w.constList(s.X); ok {
				if id, ok := unparen(s.Value).(*ast.Ident); ok {
					if v := identVar(w.info(), id); v != nil {
						sv := strVal{known: true, each: true}
						for _, x := range vals {
							sv.alts = append(sv.alts, []part{{s: x}})
						}
						w.env[v] = sv
					}
				}
			}
		}
		w.stmts(s.Body.List)
		pop()
		w.merge([][2]any{state(e0, m0), state(w.env, w.menv)})
	}
}

// constList returns the values of a slice or array literal of constant
// strings, such as []string{"GET", "POST"}.
func (w *walker) constList(e ast.Expr) ([]string, bool) {
	cl, ok := unparen(e).(*ast.CompositeLit)
	if !ok || len(cl.Elts) == 0 || len(cl.Elts) > maxAlts {
		return nil, false
	}
	var out []string
	for _, el := range cl.Elts {
		s, ok := w.constString(el)
		if !ok {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

func (w *walker) forget(e ast.Expr) {
	if id, ok := unparen(e).(*ast.Ident); ok {
		if v := identVar(w.info(), id); v != nil {
			delete(w.env, v)
			delete(w.menv, v)
		}
	}
}

func (w *walker) clauses(sw ast.Stmt, body *ast.BlockStmt, prefix string) {
	e0, m0 := w.snapshot()
	var states [][2]any
	hasDefault := false
	for i, c := range body.List {
		w.restore(e0, m0)
		e0, m0 = w.snapshot()
		var text string
		var list []ast.Stmt
		switch c := c.(type) {
		case *ast.CaseClause:
			if c.List == nil {
				hasDefault = true
				text = prefix + "default case"
			} else {
				var parts []string
				for _, x := range c.List {
					w.expr(x)
					parts = append(parts, w.text(x))
				}
				text = prefix + "case " + strings.Join(parts, ", ")
			}
			list = c.Body
		case *ast.CommClause:
			if c.Comm == nil {
				hasDefault = true
				text = prefix + "default case"
			} else {
				w.stmt(c.Comm)
				text = prefix + "case " + w.text(c.Comm)
			}
			list = c.Body
		}
		pop := w.push(frame{text: text, pos: c.Pos(), node: sw, branch: i})
		w.stmts(list)
		pop()
		states = append(states, state(w.env, w.menv))
	}
	if !hasDefault {
		states = append(states, state(e0, m0))
	}
	w.restore(e0, m0)
	w.merge(states)
}

func (w *walker) text(n ast.Node) string {
	var b bytes.Buffer
	printer.Fprint(&b, w.a.prog.Fset, n)
	s := strings.Join(strings.Fields(b.String()), " ")
	if len(s) > 70 {
		s = s[:67] + "..."
	}
	return s
}

// godebugCond recognizes `godebug.New("httpmuxgo121").Value() == "1"` and
// its negation, as net/http/pprof and expvar use, and evaluates it for the
// mux mode being analyzed.
func (w *walker) godebugCond(e ast.Expr) (bool, bool) {
	be, ok := unparen(e).(*ast.BinaryExpr)
	if !ok || (be.Op != token.EQL && be.Op != token.NEQ) {
		return false, false
	}
	x, y := be.X, be.Y
	if _, ok := w.constString(x); ok {
		x, y = y, x
	}
	one, ok := w.constString(y)
	if !ok || one != "1" {
		return false, false
	}
	call, ok := unparen(x).(*ast.CallExpr)
	if !ok {
		return false, false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Value" {
		return false, false
	}
	inner, ok := unparen(sel.X).(*ast.CallExpr)
	if !ok || len(inner.Args) != 1 {
		return false, false
	}
	isel, ok := inner.Fun.(*ast.SelectorExpr)
	if !ok || isel.Sel.Name != "New" {
		return false, false
	}
	f, ok := w.info().Uses[isel.Sel].(*types.Func)
	if !ok || f.Pkg() == nil || !strings.HasSuffix(f.Pkg().Path(), "godebug") {
		return false, false
	}
	name, ok := w.constString(inner.Args[0])
	if !ok || strings.TrimPrefix(name, "#") != "httpmuxgo121" {
		return false, false
	}
	isOne := w.a.legacy
	if be.Op == token.EQL {
		return isOne, true
	}
	return !isOne, true
}

func (w *walker) constString(e ast.Expr) (string, bool) {
	tv, ok := w.info().Types[e]
	if !ok || tv.Value == nil || tv.Value.Kind() != constant.String {
		return "", false
	}
	return constant.StringVal(tv.Value), true
}

// eval returns what is known about a string expression.
func (w *walker) eval(e ast.Expr) strVal {
	if s, ok := w.constString(e); ok {
		return constStr(s)
	}
	e = unparen(e)
	switch x := e.(type) {
	case *ast.Ident:
		v, ok := w.info().Uses[x].(*types.Var)
		if !ok {
			return strVal{}
		}
		if pp, ok := w.a.paramOf[v]; ok {
			if val, ok := w.env[v]; ok {
				return val
			}
			return strVal{known: true, alts: [][]part{{{isParam: true, fn: pp.fn, idx: pp.idx}}}}
		}
		if val, ok := w.env[v]; ok {
			return val
		}
	case *ast.BinaryExpr:
		if x.Op == token.ADD {
			return concat(w.eval(x.X), w.eval(x.Y))
		}
	}
	return strVal{}
}

func (w *walker) assign(lhs, rhs []ast.Expr, tok token.Token) {
	for _, r := range rhs {
		w.expr(r)
	}
	if len(lhs) != len(rhs) {
		for _, l := range lhs {
			w.forget(l)
		}
		return
	}
	for i, l := range lhs {
		r := rhs[i]
		t := w.info().TypeOf(l)
		if id, ok := unparen(l).(*ast.Ident); ok && t == nil {
			if v := identVar(w.info(), id); v != nil {
				t = v.Type()
			}
		}
		if isStringType(t) {
			if id, ok := unparen(l).(*ast.Ident); ok {
				if v := identVar(w.info(), id); v != nil {
					switch tok {
					case token.ASSIGN, token.DEFINE:
						w.env[v] = w.eval(r)
					case token.ADD_ASSIGN:
						cur, ok := w.env[v]
						if !ok {
							cur = w.eval(id)
						}
						w.env[v] = concat(cur, w.eval(r))
					default:
						w.env[v] = strVal{}
					}
				}
			}
			continue
		}
		if !w.a.isMuxType(t) {
			continue
		}
		ref := w.muxRef(r)
		if id, ok := unparen(l).(*ast.Ident); ok {
			v := identVar(w.info(), id)
			if v == nil {
				continue
			}
			if v.Parent() != nil && v.Parent() != v.Pkg().Scope() {
				if _, isParam := w.a.paramOf[v]; !isParam {
					// A local variable keeps its own key, so func literals
					// that capture it agree with this function. A concrete
					// value is joined to it; a parameter is remembered, so
					// callers can substitute their argument.
					switch ref.kind {
					case refParam:
						w.menv[v] = ref
					case refConcrete:
						delete(w.menv, v)
						w.fn.items = append(w.fn.items, &item{isUnion: true, a: w.varRef(v), b: ref, pkg: w.p})
					default:
						delete(w.menv, v)
					}
					continue
				}
			}
		}
		lref := w.muxRef(l)
		if lref.kind != refUnknown && ref.kind != refUnknown {
			w.fn.items = append(w.fn.items, &item{isUnion: true, a: lref, b: ref, pkg: w.p})
		}
	}
}

func (w *walker) returns(s *ast.ReturnStmt) {
	var sig *types.Signature
	if w.fn.obj != nil {
		sig = w.fn.obj.Type().(*types.Signature)
	} else if w.fn.lit != nil {
		sig, _ = w.info().TypeOf(w.fn.lit).(*types.Signature)
	}
	if sig == nil || sig.Results().Len() != len(s.Results) {
		return
	}
	for i, r := range s.Results {
		if !w.a.isMuxType(sig.Results().At(i).Type()) {
			continue
		}
		ref := w.muxRef(r)
		if ref.kind == refUnknown {
			continue
		}
		key := resultKey{w.fn}
		w.a.keyDesc[key] = "the mux " + w.fn.name + "() returns"
		w.fn.items = append(w.fn.items, &item{isUnion: true, a: muxRef{kind: refConcrete, key: key}, b: ref, pkg: w.p})
	}
}

// muxRef works out which mux an expression of type *http.ServeMux is.
func (w *walker) muxRef(e ast.Expr) muxRef {
	e = unparen(e)
	info := w.info()
	switch x := e.(type) {
	case *ast.Ident:
		v := identVar(info, x)
		if v == nil {
			return muxRef{}
		}
		return w.varRef(v)
	case *ast.SelectorExpr:
		if sel := info.Selections[x]; sel != nil {
			if sel.Kind() == types.FieldVal {
				v := sel.Obj().(*types.Var)
				w.describeField(v)
				return muxRef{kind: refConcrete, key: v}
			}
			return muxRef{}
		}
		if v, ok := info.Uses[x.Sel].(*types.Var); ok {
			return w.varRef(v)
		}
	case *ast.CallExpr:
		f := w.callee(x)
		if f == nil {
			return muxRef{}
		}
		if f == w.a.newServeMux {
			w.a.keyDesc[x] = "the mux made by http.NewServeMux() at " + w.a.pos(x.Pos())
			return muxRef{kind: refConcrete, key: x}
		}
		if fi := w.a.byObj[f]; fi != nil {
			key := resultKey{fi}
			w.a.keyDesc[key] = "the mux " + fi.name + "() returns"
			return muxRef{kind: refConcrete, key: key}
		}
	case *ast.UnaryExpr:
		if x.Op == token.AND {
			if cl, ok := unparen(x.X).(*ast.CompositeLit); ok {
				w.a.keyDesc[cl] = "the mux made at " + w.a.pos(cl.Pos())
				return muxRef{kind: refConcrete, key: cl}
			}
			return w.muxRef(x.X)
		}
	case *ast.StarExpr:
		return w.muxRef(x.X)
	}
	return muxRef{}
}

func (w *walker) varRef(v *types.Var) muxRef {
	if v == w.a.defaultServeMux {
		return muxRef{kind: refConcrete, key: defaultKey{}}
	}
	if pp, ok := w.a.paramOf[v]; ok {
		if r, ok := w.menv[v]; ok {
			return r
		}
		return muxRef{kind: refParam, fn: pp.fn, idx: pp.idx}
	}
	if r, ok := w.menv[v]; ok {
		return r
	}
	if _, ok := w.a.keyDesc[v]; !ok {
		if v.Parent() == v.Pkg().Scope() {
			w.a.keyDesc[v] = "package variable " + v.Pkg().Name() + "." + v.Name()
		} else {
			w.a.keyDesc[v] = "variable " + v.Name() + " (" + w.a.pos(v.Pos()) + ")"
		}
	}
	return muxRef{kind: refConcrete, key: v}
}

func (w *walker) describeField(v *types.Var) {
	if _, ok := w.a.keyDesc[v]; ok {
		return
	}
	w.a.keyDesc[v] = "field " + v.Name() + " (" + w.a.pos(v.Pos()) + ")"
}

func (a *analyzer) pos(p token.Pos) string {
	ps := a.prog.Fset.Position(p)
	return relPath(ps.Filename) + ":" + itoa(ps.Line)
}

// callee returns the static function a call goes to, or nil.
func (w *walker) callee(c *ast.CallExpr) *types.Func {
	info := w.info()
	if tv, ok := info.Types[c.Fun]; ok && tv.IsType() {
		return nil
	}
	fun := unparen(c.Fun)
	switch f := fun.(type) {
	case *ast.IndexExpr:
		fun = f.X
	case *ast.IndexListExpr:
		fun = f.X
	}
	switch f := unparen(fun).(type) {
	case *ast.Ident:
		fn, _ := info.Uses[f].(*types.Func)
		return origin(fn)
	case *ast.SelectorExpr:
		if sel := info.Selections[f]; sel != nil {
			if sel.Kind() != types.MethodVal {
				return nil
			}
			fn, _ := sel.Obj().(*types.Func)
			if fn != nil && types.IsInterface(sel.Recv()) {
				return nil
			}
			return origin(fn)
		}
		fn, _ := info.Uses[f.Sel].(*types.Func)
		return origin(fn)
	}
	return nil
}

// expr scans an expression for calls, struct literals and func literals.
func (w *walker) expr(e ast.Expr) {
	if e == nil {
		return
	}
	ast.Inspect(e, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			fi := w.a.byLit[n]
			if fi != nil && fi.callable {
				return false
			}
			// A func literal that is passed somewhere or called at once is
			// analyzed as part of this function.
			e0, m0 := w.snapshot()
			pop := w.push(frame{text: "inside a func literal", pos: n.Pos()})
			w.stmts(n.Body.List)
			pop()
			w.restore(e0, m0)
			return false
		case *ast.CallExpr:
			w.call(n)
		case *ast.CompositeLit:
			w.compositeLit(n)
		}
		return true
	})
}

func (w *walker) compositeLit(cl *ast.CompositeLit) {
	for _, el := range cl.Elts {
		kv, ok := el.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		key, ok := kv.Key.(*ast.Ident)
		if !ok {
			continue
		}
		fv, ok := w.info().Uses[key].(*types.Var)
		if !ok || !fv.IsField() || !w.a.isMuxType(fv.Type()) {
			continue
		}
		ref := w.muxRef(kv.Value)
		if ref.kind == refUnknown {
			continue
		}
		w.describeField(fv)
		w.fn.items = append(w.fn.items, &item{isUnion: true, a: muxRef{kind: refConcrete, key: fv}, b: ref, pkg: w.p})
	}
}

func (w *walker) call(c *ast.CallExpr) {
	info := w.info()
	f := w.callee(c)
	if f != nil && (f == w.a.handleFn || f == w.a.handleFuncFn || f == w.a.muxHandle || f == w.a.muxHandleFunc) {
		if len(c.Args) != 2 {
			return
		}
		var ref muxRef
		if f == w.a.handleFn || f == w.a.handleFuncFn {
			ref = muxRef{kind: refConcrete, key: defaultKey{}}
		} else {
			ref = w.receiverRef(c)
		}
		it := &item{
			mux:     ref,
			pat:     w.eval(c.Args[0]),
			patExpr: c.Args[0],
			handler: w.handler(c.Args[1]),
			pos:     c.Pos(),
			pkg:     w.p,
			conds:   append([]frame{}, w.conds...),
		}
		w.fn.items = append(w.fn.items, it)
		return
	}
	// Handle or HandleFunc on an interface: a route muxclash can't place.
	if sel, ok := unparen(c.Fun).(*ast.SelectorExpr); ok && f == nil && len(c.Args) == 2 && (sel.Sel.Name == "Handle" || sel.Sel.Name == "HandleFunc") {
		if s := info.Selections[sel]; s != nil && types.IsInterface(s.Recv()) && isStringType(info.TypeOf(c.Args[0])) {
			w.a.unfollowed = append(w.a.unfollowed, unfollowed{pos: c.Pos(), what: "an interface (" + w.text(sel) + ")", iface: true})
			return
		}
	}
	var callee *fnInfo
	if f != nil {
		callee = w.a.byObj[f]
	} else if id, ok := unparen(c.Fun).(*ast.Ident); ok {
		if v, ok := info.Uses[id].(*types.Var); ok {
			callee = w.a.litByVar[v]
		}
	}
	if callee == nil {
		// A mux handed to code muxclash can't see into, as a parameter that
		// can register routes: a *ServeMux, or an interface with a Handle
		// or HandleFunc method. Passing it on as an http.Handler is serving,
		// not registering, and isn't noted.
		sig, _ := info.TypeOf(c.Fun).(*types.Signature)
		for i, arg := range c.Args {
			if !w.a.isMuxType(info.TypeOf(arg)) || sig == nil {
				continue
			}
			var pt types.Type
			switch {
			case i < sig.Params().Len()-1 || (i < sig.Params().Len() && !sig.Variadic()):
				pt = sig.Params().At(i).Type()
			case sig.Variadic() && sig.Params().Len() > 0:
				if sl, ok := sig.Params().At(sig.Params().Len() - 1).Type().(*types.Slice); ok {
					pt = sl.Elem()
				}
			}
			if pt == nil || !w.a.canRegister(pt) {
				continue
			}
			what := "a call muxclash can't follow"
			if f != nil {
				what = f.FullName()
			}
			w.a.unfollowed = append(w.a.unfollowed, unfollowed{pos: arg.Pos(), what: what})
		}
		return
	}
	cs := &callSite{callee: callee, pos: c.Pos(), conds: append([]frame{}, w.conds...),
		muxArgs: map[int]muxRef{}, strArgs: map[int]strVal{}, hArgs: map[int]handlerVal{}}
	for i, arg := range c.Args {
		if i >= len(callee.params) {
			break
		}
		pt := callee.params[i].Type()
		switch {
		case w.a.isMuxType(pt):
			cs.muxArgs[i] = w.muxRef(arg)
		case isStringType(pt):
			cs.strArgs[i] = w.eval(arg)
		case w.a.isHandlerType(pt):
			cs.hArgs[i] = w.handler(arg)
		}
	}
	callee.callers++
	w.fn.calls = append(w.fn.calls, cs)
}

// receiverRef finds the mux of mux.Handle(...), including a ServeMux
// embedded in a struct.
func (w *walker) receiverRef(c *ast.CallExpr) muxRef {
	sel, ok := unparen(c.Fun).(*ast.SelectorExpr)
	if !ok {
		return muxRef{}
	}
	s := w.info().Selections[sel]
	if s != nil && len(s.Index()) > 1 {
		// Promoted through embedded fields: the mux is the last embedded field.
		t := s.Recv()
		var field *types.Var
		for _, i := range s.Index()[:len(s.Index())-1] {
			if p, ok := t.Underlying().(*types.Pointer); ok {
				t = p.Elem()
			}
			st, ok := t.Underlying().(*types.Struct)
			if !ok {
				return muxRef{}
			}
			field = st.Field(i)
			t = field.Type()
		}
		if field != nil {
			w.describeField(field)
			return muxRef{kind: refConcrete, key: field}
		}
	}
	return w.muxRef(sel.X)
}

func (w *walker) handler(e ast.Expr) handlerVal {
	e = unparen(e)
	info := w.info()
	switch x := e.(type) {
	case *ast.FuncLit:
		if fi := w.a.byLit[x]; fi != nil {
			return handlerVal{fn: fi}
		}
	case *ast.Ident:
		if x.Name == "nil" {
			if _, ok := info.Uses[x].(*types.Nil); ok {
				return handlerVal{isNil: true}
			}
		}
		switch o := info.Uses[x].(type) {
		case *types.Func:
			if fi := w.a.byObj[origin(o)]; fi != nil {
				return handlerVal{fn: fi}
			}
		case *types.Var:
			if fi := w.a.litByVar[o]; fi != nil {
				return handlerVal{fn: fi}
			}
			if pp, ok := w.a.paramOf[o]; ok {
				return handlerVal{isParam: true, pfn: pp.fn, idx: pp.idx}
			}
		}
	case *ast.SelectorExpr:
		var fn *types.Func
		if sel := info.Selections[x]; sel != nil {
			if sel.Kind() == types.MethodVal && !types.IsInterface(sel.Recv()) {
				fn, _ = sel.Obj().(*types.Func)
			}
		} else {
			fn, _ = info.Uses[x.Sel].(*types.Func)
		}
		if fi := w.a.byObj[origin(fn)]; fi != nil {
			return handlerVal{fn: fi}
		}
	case *ast.CallExpr:
		if tv, ok := info.Types[x.Fun]; ok && tv.IsType() {
			if len(x.Args) == 1 && w.a.handlerFuncType != nil && types.Identical(tv.Type, w.a.handlerFuncType) {
				return w.handler(x.Args[0])
			}
			return handlerVal{}
		}
		// Middleware: a call that wraps exactly one handler, such as
		// logged(h) or auth(http.HandlerFunc(h)), is taken to call it.
		var found []handlerVal
		for _, arg := range x.Args {
			if !w.a.isHandlerType(info.TypeOf(arg)) {
				continue
			}
			if h := w.handler(arg); h.fn != nil || h.isParam {
				found = append(found, h)
			}
		}
		if len(found) == 1 {
			found[0].wrapped = true
			return found[0]
		}
	}
	return handlerVal{}
}

// pathValues lists the r.PathValue("name") calls in a handler's body.
func (a *analyzer) pathValues(fi *fnInfo) []pathValueUse {
	if fi.pvDone {
		return fi.pathValues
	}
	fi.pvDone = true
	if a.pathValue == nil {
		return nil
	}
	info := fi.pkg.Info
	ast.Inspect(fi.body, func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok || len(c.Args) != 1 {
			return true
		}
		sel, ok := c.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "PathValue" {
			return true
		}
		s := info.Selections[sel]
		if s == nil || s.Obj() != a.pathValue {
			return true
		}
		tv := info.Types[c.Args[0]]
		if tv.Value == nil || tv.Value.Kind() != constant.String {
			return true
		}
		fi.pathValues = append(fi.pathValues, pathValueUse{name: constant.StringVal(tv.Value), pos: c.Pos()})
		return true
	})
	return fi.pathValues
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
