package expr

import (
	"context"
	"testing"
)

func FuzzCompileTemplate(f *testing.F) {
	for _, s := range []string{
		"hello {{ args.x }}",
		`{{ jsonStringify({"a": item.id}) }}`,
		`escaped \{{notExpr\}}`,
		`{{ "a}}b" }}`,
		`{{ args.x`,
		`{{   }}`,
		`plain literal`,
	} {
		f.Add(s)
	}
	e, err := NewEngine()
	if err != nil {
		f.Fatal(err)
	}
	ctx := context.Background()
	scope := &Scope{Args: map[string]any{"x": "v"}, Item: map[string]any{"id": "i"}}
	f.Fuzz(func(t *testing.T, src string) {
		tmpl, err := e.CompileTemplate(ScopePipelineStage, src)
		if err != nil {
			return
		}
		_, _ = tmpl.Render(ctx, scope)
	})
}
