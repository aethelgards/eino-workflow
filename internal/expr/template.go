package expr

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/aethelgards/eino-workflow/pkg/dsl"
)

type templateSegment interface {
	render(ctx context.Context, scope *Scope) (string, error)
}

type literalSegment struct {
	text string
}

func (s *literalSegment) render(_ context.Context, _ *Scope) (string, error) {
	return s.text, nil
}

type exprSegment struct {
	prg *Program
}

func (s *exprSegment) render(ctx context.Context, scope *Scope) (string, error) {
	v, err := s.prg.Eval(ctx, scope)
	if err != nil {
		return "", err
	}
	return renderValue(v)
}

// Template is a parsed {{ ... }} interpolation template.
type Template struct {
	kind     ScopeKind
	src      string
	segments []templateSegment
}

func (t *Template) Source() string  { return t.src }
func (t *Template) Kind() ScopeKind { return t.kind }

// Programs returns the compiled expression programs embedded in the template.
func (t *Template) Programs() []*Program {
	out := make([]*Program, 0, len(t.segments))
	for _, seg := range t.segments {
		if es, ok := seg.(*exprSegment); ok {
			out = append(out, es.prg)
		}
	}
	return out
}

func (t *Template) Render(ctx context.Context, scope *Scope) (string, error) {
	var b strings.Builder
	for _, seg := range t.segments {
		s, err := seg.render(ctx, scope)
		if err != nil {
			return "", err
		}
		b.WriteString(s)
	}
	return b.String(), nil
}

type compileFunc func(ScopeKind, string) (*Program, error)

// parseTemplate implements the lexical-aware FSM that safely handles escaped
// braces, CEL string literals and nested map literals inside interpolation.
func parseTemplate(kind ScopeKind, src string, compile compileFunc) (*Template, error) {
	segs := make([]templateSegment, 0, 4)
	var lit strings.Builder

	flush := func() {
		if lit.Len() > 0 {
			segs = append(segs, &literalSegment{text: lit.String()})
			lit.Reset()
		}
	}

	i := 0
	for i < len(src) {
		// Escaped literal braces: \{{ -> {{ and \}} -> }}
		if src[i] == '\\' && i+2 < len(src) &&
			((src[i+1] == '{' && src[i+2] == '{') || (src[i+1] == '}' && src[i+2] == '}')) {
			lit.WriteByte(src[i+1])
			lit.WriteByte(src[i+2])
			i += 3
			continue
		}
		if src[i] == '{' && i+1 < len(src) && src[i+1] == '{' {
			flush()
			start := i + 2
			end, err := scanExpr(src, start)
			if err != nil {
				return nil, err
			}
			exprSrc := strings.TrimSpace(src[start : end-2])
			if exprSrc == "" {
				return nil, &dsl.ValidationError{
					Code:    dsl.ErrTemplateEmptyExpr,
					Message: fmt.Sprintf("empty interpolation at byte offset %d", i),
				}
			}
			prg, err := compile(kind, exprSrc)
			if err != nil {
				return nil, err
			}
			segs = append(segs, &exprSegment{prg: prg})
			i = end
			continue
		}
		if src[i] == '}' && i+1 < len(src) && src[i+1] == '}' {
			return nil, &dsl.ValidationError{
				Code:    dsl.ErrTemplateUnmatchedClose,
				Message: fmt.Sprintf("unmatched '}}' at byte offset %d", i),
			}
		}
		lit.WriteByte(src[i])
		i++
	}
	flush()
	return &Template{kind: kind, src: src, segments: segs}, nil
}

// scanExpr returns the byte index just past the closing "}}" that terminates an
// interpolation starting at start. It tracks CEL map-literal brace depth and
// string literals so inner "}}" cannot prematurely terminate the expression.
func scanExpr(src string, start int) (int, error) {
	i := start
	braceDepth := 0
	for i < len(src) {
		c := src[i]
		if c == '\'' || c == '"' {
			quote := c
			i++
			for i < len(src) {
				if src[i] == '\\' {
					i += 2
					continue
				}
				if src[i] == quote {
					i++
					break
				}
				i++
			}
			continue
		}
		switch c {
		case '{':
			braceDepth++
			i++
		case '}':
			if braceDepth == 0 {
				if i+1 < len(src) && src[i+1] == '}' {
					return i + 2, nil
				}
				i++
				continue
			}
			braceDepth--
			i++
		default:
			i++
		}
	}
	return 0, &dsl.ValidationError{
		Code:    dsl.ErrTemplateUnclosedExpr,
		Message: fmt.Sprintf("unclosed interpolation starting at byte offset %d", start-2),
	}
}

// renderValue stringifies an evaluated CEL result deterministically.
func renderValue(v any) (string, error) {
	switch t := v.(type) {
	case nil:
		return "", nil
	case string:
		return t, nil
	case bool:
		return strconv.FormatBool(t), nil
	case int64:
		return strconv.FormatInt(t, 10), nil
	case int:
		return strconv.Itoa(t), nil
	case float64:
		return strconv.FormatFloat(t, 'g', -1, 64), nil
	default:
		b, err := dsl.CanonicalizeJSON(t)
		if err != nil {
			return "", &dsl.ValidationError{
				Code:    dsl.ErrCELSyntaxOrType,
				Message: fmt.Sprintf("cannot render value of type %T: %v", v, err),
			}
		}
		return string(b), nil
	}
}
