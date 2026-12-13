package validator

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/aethelgards/eino-workflow/pkg/dsl"
)

var prototypeKeys = map[string]struct{}{
	"__proto__":   {},
	"constructor": {},
	"prototype":   {},
}

type scanFrame struct {
	isObject  bool
	expectKey bool
	path      string
	childPath string
	keys      map[string]struct{}
}

// runGuard executes stage 1: size, UTF-8, streaming depth/duplicate/pollution
// scan, then strict decoding.
func runGuard(raw []byte, cfg *validateConfig) (*dsl.WorkflowDSL, error) {
	if len(raw) == 0 {
		return nil, &dsl.ValidationError{Code: dsl.ErrEmptyPayload, Path: "$", Message: "empty payload"}
	}
	if len(raw) > cfg.maxBytes {
		return nil, &dsl.ValidationError{
			Code:    dsl.ErrPayloadTooLarge,
			Path:    "$",
			Message: fmt.Sprintf("payload size %d exceeds limit %d bytes", len(raw), cfg.maxBytes),
		}
	}
	if !utf8.Valid(raw) {
		return nil, &dsl.ValidationError{Code: dsl.ErrInvalidUTF8OrJSON, Path: "$", Message: "payload is not valid UTF-8"}
	}
	if err := scanJSON(raw, cfg); err != nil {
		return nil, err
	}
	return strictDecode(raw)
}

func scanJSON(raw []byte, cfg *validateConfig) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var stack []*scanFrame

	top := func() *scanFrame {
		if len(stack) == 0 {
			return nil
		}
		return stack[len(stack)-1]
	}

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return &dsl.ValidationError{Code: dsl.ErrInvalidUTF8OrJSON, Path: "$", Message: err.Error()}
		}

		switch t := tok.(type) {
		case json.Delim:
			switch t {
			case '{', '[':
				parent := top()
				childPath := "$"
				if parent != nil {
					if parent.childPath != "" {
						childPath = parent.childPath
					} else {
						childPath = parent.path + "[]"
					}
					parent.childPath = ""
				}
				f := &scanFrame{isObject: t == '{', path: childPath}
				if f.isObject {
					f.expectKey = true
					f.keys = make(map[string]struct{})
				}
				stack = append(stack, f)
				if len(stack) > cfg.maxDepth {
					return &dsl.ValidationError{
						Code:    dsl.ErrJSONDepthExceeded,
						Path:    childPath,
						Message: fmt.Sprintf("JSON nesting depth exceeds %d", cfg.maxDepth),
					}
				}
			case '}', ']':
				if len(stack) == 0 {
					return &dsl.ValidationError{Code: dsl.ErrInvalidUTF8OrJSON, Path: "$", Message: "unexpected closing delimiter"}
				}
				stack = stack[:len(stack)-1]
				if p := top(); p != nil && p.isObject {
					p.expectKey = true
				}
			}
		case string:
			f := top()
			if f == nil {
				return &dsl.ValidationError{Code: dsl.ErrInvalidUTF8OrJSON, Path: "$", Message: "unexpected string token at root"}
			}
			if f.isObject && f.expectKey {
				keyPath := f.path + "." + t
				if _, dup := f.keys[t]; dup {
					return &dsl.ValidationError{
						Code:    dsl.ErrDuplicateJSONKey,
						Path:    keyPath,
						Message: fmt.Sprintf("duplicate JSON key %q", t),
					}
				}
				if _, bad := prototypeKeys[t]; bad {
					return &dsl.ValidationError{
						Code:    dsl.ErrPrototypePollutionKey,
						Path:    keyPath,
						Message: fmt.Sprintf("prototype pollution key %q is not allowed", t),
					}
				}
				f.keys[t] = struct{}{}
				f.expectKey = false
				f.childPath = keyPath
			} else if f.isObject {
				f.expectKey = true
			}
		default:
			if f := top(); f != nil && f.isObject {
				f.expectKey = true
			}
		}
	}
	return nil
}

func strictDecode(raw []byte) (*dsl.WorkflowDSL, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var wf dsl.WorkflowDSL
	if err := dec.Decode(&wf); err != nil {
		return nil, classifyDecodeError(err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, &dsl.ValidationError{
			Code:    dsl.ErrInvalidUTF8OrJSON,
			Path:    "$",
			Message: "unexpected trailing tokens after root JSON object",
		}
	}
	return &wf, nil
}

func classifyDecodeError(err error) error {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "unknown field"):
		return &dsl.ValidationError{Code: dsl.ErrUnknownField, Path: "$", Message: msg}
	case strings.Contains(msg, "cannot unmarshal"):
		return &dsl.ValidationError{Code: dsl.ErrInvalidUTF8OrJSON, Path: "$", Message: msg}
	default:
		return &dsl.ValidationError{Code: dsl.ErrInvalidUTF8OrJSON, Path: "$", Message: msg}
	}
}
