package expr

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/aethelgards/eino-workflow/pkg/dsl"
)

func newEngine(t *testing.T) *Engine {
	t.Helper()
	e, err := NewEngine()
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	return e
}

func codeIs(err error, code dsl.ErrorCode) bool {
	if err == nil {
		return false
	}
	ve, ok := errors.AsType[*dsl.ValidationError](err)
	return ok && ve.Code == code
}

func TestEngineEval(t *testing.T) {
	e := newEngine(t)
	ctx := context.Background()
	scope := &Scope{Args: map[string]any{"x": int64(2)}, Vars: map[string]any{"y": "hello"}}

	v, err := e.Eval(ctx, ScopeGlobal, "args.x + 3", scope)
	if err != nil {
		t.Fatalf("eval: %v", err)
	}
	if v.(int64) != 5 {
		t.Fatalf("want 5, got %v", v)
	}

	b, err := e.EvalBool(ctx, ScopeGlobal, "vars.y == 'hello'", scope)
	if err != nil || !b {
		t.Fatalf("EvalBool: %v %v", b, err)
	}
}

func TestCompileBoolType(t *testing.T) {
	e := newEngine(t)
	if _, err := e.CompileBool(ScopeGlobal, `"hello"`); !codeIs(err, dsl.ErrCELConditionNotBool) {
		t.Fatalf("want E1307, got %v", err)
	}
	if _, err := e.CompileBool(ScopeGlobal, "1 < 2"); err != nil {
		t.Fatalf("valid bool: %v", err)
	}
}

func TestScopeVisibility(t *testing.T) {
	e := newEngine(t)
	ctx := context.Background()

	if _, err := e.Eval(ctx, ScopeGlobal, "item.x", &Scope{}); !codeIs(err, dsl.ErrCELSyntaxOrType) {
		t.Fatalf("global item must be undeclared, got %v", err)
	}
	scope := &Scope{Item: map[string]any{"x": "v"}}
	v, err := e.Eval(ctx, ScopeParallelItem, "item.x", scope)
	if err != nil || v != "v" {
		t.Fatalf("parallel item: %v %v", v, err)
	}
}

func TestNonDeterministicBlocked(t *testing.T) {
	e := newEngine(t)
	for _, src := range []string{"now()", "random()", `env("PATH")`} {
		_, err := e.Compile(ScopeGlobal, src)
		if err == nil {
			t.Fatalf("%q should be rejected", src)
		}
		if !codeIs(err, dsl.ErrCELSyntaxOrType) && !codeIs(err, dsl.ErrCELNonDeterministicCall) {
			t.Fatalf("%q want E1301/E1302, got %v", src, err)
		}
	}
}

func TestNodeRefs(t *testing.T) {
	e := newEngine(t)
	p, err := e.Compile(ScopeGlobal, "nodes.ghost.output")
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	refs := p.NodeRefs()
	if len(refs) != 1 || refs[0] != "ghost" {
		t.Fatalf("want refs [ghost], got %v", refs)
	}
}

func TestTemplateFSM(t *testing.T) {
	e := newEngine(t)
	ctx := context.Background()
	scope := &Scope{
		Args: map[string]any{"x": "world"},
		Item: map[string]any{"id": "i1"},
	}

	cases := []struct{ src, want string }{
		{`Hello {{ args.x }}`, "Hello world"},
		{`Escaped \{{notExpr\}}`, "Escaped {{notExpr}}"},
		{`{{ "a}}b" }}`, "a}}b"},
		{`{{ jsonStringify({"a": 1}) }}`, `{"a":1}`},
		{`{{ jsonStringify({"b": item.id, "a": args.x}) }}`, `{"a":"world","b":"i1"}`},
	}
	for _, tc := range cases {
		got, err := e.RenderTemplate(ctx, ScopeParallelItem, tc.src, scope)
		if err != nil {
			t.Fatalf("render %q: %v", tc.src, err)
		}
		if got != tc.want {
			t.Fatalf("render %q = %q, want %q", tc.src, got, tc.want)
		}
	}
}

func TestTemplateErrors(t *testing.T) {
	e := newEngine(t)
	if _, err := e.CompileTemplate(ScopeGlobal, `{{ args.x`); !codeIs(err, dsl.ErrTemplateUnclosedExpr) {
		t.Fatalf("want E1303, got %v", err)
	}
	if _, err := e.CompileTemplate(ScopeGlobal, `{{   }}`); !codeIs(err, dsl.ErrTemplateEmptyExpr) {
		t.Fatalf("want E1305, got %v", err)
	}
	if _, err := e.CompileTemplate(ScopeGlobal, `literal }} close`); !codeIs(err, dsl.ErrTemplateUnmatchedClose) {
		t.Fatalf("want E1304, got %v", err)
	}
}

func TestConcurrentEval(t *testing.T) {
	e := newEngine(t)
	ctx := context.Background()
	scope := &Scope{Args: map[string]any{"x": "v"}}

	var wg sync.WaitGroup
	for range 128 {
		wg.Go(func() {
			if _, err := e.RenderTemplate(ctx, ScopeGlobal, "{{ args.x }}-{{ args.x }}", scope); err != nil {
				t.Errorf("render: %v", err)
			}
			if _, err := e.Eval(ctx, ScopeGlobal, "args.x", scope); err != nil {
				t.Errorf("eval: %v", err)
			}
		})
	}
	wg.Wait()
}
