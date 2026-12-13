package expr

import (
	"context"
	"fmt"
	"strings"

	"github.com/aethelgards/eino-workflow/pkg/dsl"
	"github.com/google/cel-go/cel"
	celast "github.com/google/cel-go/common/ast"
	"github.com/google/cel-go/common/types"
	"golang.org/x/sync/singleflight"
)

const (
	defaultCostLimit          = 100_000
	defaultInterruptFrequency = 100
	defaultCacheCapacity      = 4096
)

type EngineOptions struct {
	CostLimit               uint64
	InterruptCheckFrequency uint
	CacheCapacity           int
	StrictNullInterpolation bool
}

type EngineOption func(*EngineOptions)

func WithCostLimit(n uint64) EngineOption {
	return func(o *EngineOptions) {
		if n > 0 {
			o.CostLimit = n
		}
	}
}

func WithInterruptCheckFrequency(n uint) EngineOption {
	return func(o *EngineOptions) {
		if n > 0 {
			o.InterruptCheckFrequency = n
		}
	}
}

func WithCacheCapacity(n int) EngineOption {
	return func(o *EngineOptions) {
		if n > 0 {
			o.CacheCapacity = n
		}
	}
}

// Engine is a thread-safe deterministic CEL compile / cache / eval engine.
type Engine struct {
	envs  map[ScopeKind]*cel.Env
	cache *CompiledCache
	opts  EngineOptions
	sf    singleflight.Group
}

// Program is an immutable compiled CEL program handle.
type Program struct {
	prg  cel.Program
	typ  *cel.Type
	refs []string
	src  string
	kind ScopeKind
}

func (p *Program) Type() *cel.Type    { return p.typ }
func (p *Program) Source() string     { return p.src }
func (p *Program) Kind() ScopeKind    { return p.kind }
func (p *Program) NodeRefs() []string { return p.refs }

func NewEngine(opts ...EngineOption) (*Engine, error) {
	cfg := EngineOptions{
		CostLimit:               defaultCostLimit,
		InterruptCheckFrequency: defaultInterruptFrequency,
		CacheCapacity:           defaultCacheCapacity,
	}
	for _, o := range opts {
		o(&cfg)
	}
	e := &Engine{
		envs:  make(map[ScopeKind]*cel.Env, 5),
		cache: NewCompiledCache(cfg.CacheCapacity),
		opts:  cfg,
	}
	for _, kind := range []ScopeKind{
		ScopeGlobal, ScopeParallelItem, ScopePipelineStage, ScopeLoopGuard, ScopeTransformOp,
	} {
		env, err := newEnv(kind)
		if err != nil {
			return nil, fmt.Errorf("expr: build env for %s: %w", kind, err)
		}
		e.envs[kind] = env
	}
	return e, nil
}

var varTypes = map[string]*cel.Type{
	"args":      cel.MapType(cel.StringType, cel.DynType),
	"vars":      cel.MapType(cel.StringType, cel.DynType),
	"nodes":     cel.MapType(cel.StringType, cel.MapType(cel.StringType, cel.DynType)),
	"budget":    cel.MapType(cel.StringType, cel.DynType),
	"item":      cel.DynType,
	"index":     cel.IntType,
	"prev":      cel.DynType,
	loopVarName: cel.MapType(cel.StringType, cel.IntType),
}

func newEnv(kind ScopeKind) (*cel.Env, error) {
	opts := make([]cel.EnvOption, 0, 16)
	for _, name := range kind.visibleVars() {
		opts = append(opts, cel.Variable(name, varTypes[name]))
	}
	opts = append(opts, customFunctions()...)
	return cel.NewEnv(opts...)
}

func (e *Engine) Compile(kind ScopeKind, exprSrc string) (*Program, error) {
	key := makeCacheKey(kind, exprSrc)
	if p, ok := e.cache.Get(key); ok {
		return p, nil
	}
	flightKey := fmt.Sprintf("%d:%x", kind, key.hash)
	v, err, _ := e.sf.Do(flightKey, func() (any, error) {
		if p, ok := e.cache.Get(key); ok {
			return p, nil
		}
		p, cerr := e.compileUncached(kind, exprSrc)
		if cerr != nil {
			return nil, cerr
		}
		e.cache.Put(key, p)
		return p, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(*Program), nil
}

func (e *Engine) compileUncached(kind ScopeKind, exprSrc string) (*Program, error) {
	env, ok := e.envs[kind]
	if !ok {
		return nil, &dsl.ValidationError{Code: dsl.ErrCELSyntaxOrType, Message: fmt.Sprintf("unknown scope kind %d", kind)}
	}
	ast, issues := env.Compile(rewriteReserved(exprSrc))
	if issues != nil && issues.Err() != nil {
		return nil, &dsl.ValidationError{Code: dsl.ErrCELSyntaxOrType, Message: issues.Err().Error()}
	}
	if err := auditDeterministic(ast); err != nil {
		return nil, err
	}
	prg, err := env.Program(ast,
		cel.CostLimit(e.opts.CostLimit),
		cel.InterruptCheckFrequency(e.opts.InterruptCheckFrequency))
	if err != nil {
		return nil, &dsl.ValidationError{Code: dsl.ErrCELSyntaxOrType, Message: err.Error()}
	}
	return &Program{
		prg:  prg,
		typ:  ast.OutputType(),
		refs: collectNodeRefs(ast),
		src:  exprSrc,
		kind: kind,
	}, nil
}

// CompileBool additionally rejects expressions whose static output type is
// known to be non-bool (dyn is allowed and enforced at runtime).
func (e *Engine) CompileBool(kind ScopeKind, exprSrc string) (*Program, error) {
	p, err := e.Compile(kind, exprSrc)
	if err != nil {
		return nil, err
	}
	if !isBoolCompatible(p.typ) {
		return nil, &dsl.ValidationError{
			Code:    dsl.ErrCELConditionNotBool,
			Message: fmt.Sprintf("condition must evaluate to bool, got %s", typeName(p.typ)),
		}
	}
	return p, nil
}

func (e *Engine) CompileTemplate(kind ScopeKind, tmplSrc string) (*Template, error) {
	return parseTemplate(kind, tmplSrc, e.Compile)
}

func (e *Engine) Eval(ctx context.Context, kind ScopeKind, exprSrc string, scope *Scope) (any, error) {
	p, err := e.Compile(kind, exprSrc)
	if err != nil {
		return nil, err
	}
	return p.Eval(ctx, scope)
}

func (e *Engine) EvalBool(ctx context.Context, kind ScopeKind, exprSrc string, scope *Scope) (bool, error) {
	p, err := e.CompileBool(kind, exprSrc)
	if err != nil {
		return false, err
	}
	v, err := p.Eval(ctx, scope)
	if err != nil {
		return false, err
	}
	b, ok := v.(bool)
	if !ok {
		return false, &dsl.ValidationError{
			Code:    dsl.ErrCELConditionNotBool,
			Message: fmt.Sprintf("condition evaluated to %T, expected bool", v),
		}
	}
	return b, nil
}

func (e *Engine) RenderTemplate(ctx context.Context, kind ScopeKind, tmplSrc string, scope *Scope) (string, error) {
	t, err := e.CompileTemplate(kind, tmplSrc)
	if err != nil {
		return "", err
	}
	return t.Render(ctx, scope)
}

func (p *Program) Eval(ctx context.Context, scope *Scope) (any, error) {
	val, _, err := p.prg.ContextEval(ctx, scope.toActivation())
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "cost limit") {
			return nil, &dsl.ValidationError{Code: dsl.ErrCELCostLimitExceeded, Message: err.Error()}
		}
		return nil, &dsl.ValidationError{Code: dsl.ErrCELSyntaxOrType, Message: err.Error()}
	}
	return refToNative(val), nil
}

func isBoolCompatible(t *cel.Type) bool {
	if t == nil {
		return false
	}
	return t.IsExactType(cel.BoolType) || t.IsExactType(cel.DynType) || t.IsExactType(types.BoolType)
}

func typeName(t *cel.Type) string {
	if t == nil {
		return "<nil>"
	}
	return t.String()
}

var nondeterministicFuncs = map[string]struct{}{
	"now": {}, "random": {}, "uuid": {}, "env": {}, "readFile": {},
	"timestamp": {}, "getenv": {}, "rand": {}, "time": {}, "uuidv4": {},
}

func auditDeterministic(ast *cel.Ast) error {
	rep := ast.NativeRep()
	var auditErr error
	celast.PreOrderVisit(rep.Expr(), celast.NewExprVisitor(func(e celast.Expr) {
		if auditErr != nil || e.Kind() != celast.CallKind {
			return
		}
		name := e.AsCall().FunctionName()
		lower := strings.ToLower(name)
		if _, bad := nondeterministicFuncs[lower]; bad ||
			strings.Contains(lower, "random") ||
			strings.Contains(lower, "uuid") {
			auditErr = &dsl.ValidationError{
				Code:    dsl.ErrCELNonDeterministicCall,
				Message: fmt.Sprintf("non-deterministic function %q is not allowed", name),
			}
		}
	}))
	return auditErr
}

// rewriteReserved rewrites the CEL-reserved identifier `loop` to the safe
// activation name outside string literals.
func rewriteReserved(src string) string {
	if !strings.Contains(src, "loop") {
		return src
	}
	var b strings.Builder
	b.Grow(len(src))
	i := 0
	for i < len(src) {
		c := src[i]
		if c == '\'' || c == '"' {
			q := c
			b.WriteByte(c)
			i++
			for i < len(src) {
				ch := src[i]
				b.WriteByte(ch)
				if ch == '\\' && i+1 < len(src) {
					i++
					b.WriteByte(src[i])
					i++
					continue
				}
				i++
				if ch == q {
					break
				}
			}
			continue
		}
		if isIdentStart(c) {
			j := i + 1
			for j < len(src) && isIdentPart(src[j]) {
				j++
			}
			if word := src[i:j]; word == "loop" {
				b.WriteString(loopVarName)
			} else {
				b.WriteString(word)
			}
			i = j
			continue
		}
		b.WriteByte(c)
		i++
	}
	return b.String()
}

func isIdentStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isIdentPart(c byte) bool {
	return isIdentStart(c) || (c >= '0' && c <= '9')
}

// collectNodeRefs extracts <id> from `nodes.<id>...` (and nodes["<id>"]).
func collectNodeRefs(ast *cel.Ast) []string {
	rep := ast.NativeRep()
	seen := map[string]struct{}{}
	var refs []string
	add := func(id string) {
		if id == "" {
			return
		}
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		refs = append(refs, id)
	}
	celast.PreOrderVisit(rep.Expr(), celast.NewExprVisitor(func(e celast.Expr) {
		switch e.Kind() {
		case celast.SelectKind:
			sel := e.AsSelect()
			operand := sel.Operand()
			if operand != nil && operand.Kind() == celast.IdentKind && operand.AsIdent() == "nodes" {
				add(sel.FieldName())
			}
		case celast.CallKind:
			call := e.AsCall()
			if call.FunctionName() == "_[_]" && len(call.Args()) == 2 {
				base := call.Args()[0]
				idx := call.Args()[1]
				if base.Kind() == celast.IdentKind && base.AsIdent() == "nodes" && idx.Kind() == celast.LiteralKind {
					if s, ok := refToNative(idx.AsLiteral()).(string); ok {
						add(s)
					}
				}
			}
		}
	}))
	return refs
}
