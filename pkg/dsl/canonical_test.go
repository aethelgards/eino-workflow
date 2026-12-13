package dsl

import (
	"encoding/json"
	"testing"
)

func TestCanonicalizeJSONDeterministic(t *testing.T) {
	a := map[string]any{
		"type":     "object",
		"required": []any{"b", "a", "a"},
		"properties": map[string]any{
			"b": map[string]any{"type": "string"},
			"a": map[string]any{"type": "integer"},
		},
	}
	b := map[string]any{
		"properties": map[string]any{
			"a": map[string]any{"type": "integer"},
			"b": map[string]any{"type": "string"},
		},
		"required": []any{"a", "b"},
		"type":     "object",
	}

	ca, err := CanonicalizeJSON(a)
	if err != nil {
		t.Fatal(err)
	}
	cb, err := CanonicalizeJSON(b)
	if err != nil {
		t.Fatal(err)
	}
	if string(ca) != string(cb) {
		t.Fatalf("canonical outputs differ:\n%s\n%s", ca, cb)
	}
	if SHA256Hex(ca) != SHA256Hex(cb) {
		t.Fatal("hash mismatch for equivalent schemas")
	}

	var round map[string]any
	if err := json.Unmarshal(ca, &round); err != nil {
		t.Fatalf("canonical output is not valid JSON: %v", err)
	}
}

func TestCanonicalHashValue(t *testing.T) {
	h1, err := CanonicalHash(map[string]any{"x": 1, "y": 2})
	if err != nil {
		t.Fatal(err)
	}
	h2, err := CanonicalHash(map[string]any{"y": 2, "x": 1})
	if err != nil {
		t.Fatal(err)
	}
	if h1 != h2 || len(h1) != 64 {
		t.Fatalf("unexpected hashes %q %q", h1, h2)
	}
}
