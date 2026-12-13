package dsl

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
)

// CanonicalizeJSON produces a deterministic, compact JSON encoding of v:
//   - object keys are emitted in lexical order (encoding/json sorts maps);
//   - the unordered `required` string array is sorted and de-duplicated;
//   - HTML escaping is disabled and no extraneous whitespace is produced.
//
// The output is suitable for stable SHA256 cache keys (M5 replay).
func CanonicalizeJSON(v any) ([]byte, error) {
	normalized := normalizeCanonical(v)
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(normalized); err != nil {
		return nil, err
	}
	out := buf.Bytes()
	// Encoder.Encode appends a trailing newline; trim it for byte stability.
	out = bytes.TrimSuffix(out, []byte("\n"))
	return out, nil
}

func normalizeCanonical(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			if k == "required" {
				out[k] = normalizeRequired(val)
			} else {
				out[k] = normalizeCanonical(val)
			}
		}
		return out
	case map[string]string:
		return t
	case []any:
		out := make([]any, len(t))
		for i := range t {
			out[i] = normalizeCanonical(t[i])
		}
		return out
	case []string:
		return t
	default:
		return v
	}
}

func normalizeRequired(v any) any {
	switch t := v.(type) {
	case []any:
		set := make([]string, 0, len(t))
		for _, e := range t {
			s, ok := e.(string)
			if !ok {
				return normalizeCanonical(v)
			}
			set = append(set, s)
		}
		slices.Sort(set)
		set = slices.Compact(set)
		out := make([]any, len(set))
		for i, s := range set {
			out[i] = s
		}
		return out
	case []string:
		set := slices.Clone(t)
		slices.Sort(set)
		return slices.Compact(set)
	default:
		return normalizeCanonical(v)
	}
}

// SHA256Hex returns the lowercase hex SHA256 digest of data.
func SHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// CanonicalHash computes the canonical SHA256 hash of an arbitrary value.
func CanonicalHash(v any) (string, error) {
	canon, err := CanonicalizeJSON(v)
	if err != nil {
		return "", fmt.Errorf("canonicalize: %w", err)
	}
	return SHA256Hex(canon), nil
}
