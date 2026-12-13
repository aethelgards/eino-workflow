package expr

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/aethelgards/eino-workflow/pkg/dsl"
	"github.com/google/cel-go/cel"
	"github.com/google/cel-go/common/types"
	"github.com/google/cel-go/common/types/ref"
	"github.com/google/cel-go/common/types/traits"
)

// customFunctions registers the deterministic pure-function whitelist.
// No clock, random, environment or I/O functions are ever registered.
func customFunctions() []cel.EnvOption {
	return []cel.EnvOption{
		cel.Function("len",
			cel.Overload("len_dyn", []*cel.Type{cel.DynType}, cel.IntType,
				cel.UnaryBinding(func(v ref.Val) ref.Val { return fnLen(v) }))),
		cel.Function("contains",
			cel.Overload("contains_string_string", []*cel.Type{cel.StringType, cel.StringType}, cel.BoolType,
				cel.BinaryBinding(func(s, sub ref.Val) ref.Val {
					a, ok1 := s.Value().(string)
					b, ok2 := sub.Value().(string)
					if !ok1 || !ok2 {
						return types.NewErr("contains: expects string arguments")
					}
					return types.Bool(strings.Contains(a, b))
				}))),
		cel.Function("startsWith",
			cel.Overload("startsWith_string_string", []*cel.Type{cel.StringType, cel.StringType}, cel.BoolType,
				cel.BinaryBinding(func(s, p ref.Val) ref.Val {
					a, ok1 := s.Value().(string)
					b, ok2 := p.Value().(string)
					if !ok1 || !ok2 {
						return types.NewErr("startsWith: expects string arguments")
					}
					return types.Bool(strings.HasPrefix(a, b))
				}))),
		cel.Function("endsWith",
			cel.Overload("endsWith_string_string", []*cel.Type{cel.StringType, cel.StringType}, cel.BoolType,
				cel.BinaryBinding(func(s, sfx ref.Val) ref.Val {
					a, ok1 := s.Value().(string)
					b, ok2 := sfx.Value().(string)
					if !ok1 || !ok2 {
						return types.NewErr("endsWith: expects string arguments")
					}
					return types.Bool(strings.HasSuffix(a, b))
				}))),
		cel.Function("lower",
			cel.Overload("lower_string", []*cel.Type{cel.StringType}, cel.StringType,
				cel.UnaryBinding(func(v ref.Val) ref.Val {
					s, _ := v.Value().(string)
					return types.String(strings.ToLower(s))
				}))),
		cel.Function("upper",
			cel.Overload("upper_string", []*cel.Type{cel.StringType}, cel.StringType,
				cel.UnaryBinding(func(v ref.Val) ref.Val {
					s, _ := v.Value().(string)
					return types.String(strings.ToUpper(s))
				}))),
		cel.Function("trim",
			cel.Overload("trim_string", []*cel.Type{cel.StringType}, cel.StringType,
				cel.UnaryBinding(func(v ref.Val) ref.Val {
					s, _ := v.Value().(string)
					return types.String(strings.TrimSpace(s))
				}))),
		cel.Function("split",
			cel.Overload("split_string_string", []*cel.Type{cel.StringType, cel.StringType}, cel.ListType(cel.StringType),
				cel.BinaryBinding(func(s, sep ref.Val) ref.Val {
					a, ok1 := s.Value().(string)
					b, ok2 := sep.Value().(string)
					if !ok1 || !ok2 {
						return types.NewErr("split: expects string arguments")
					}
					return types.NewStringList(types.DefaultTypeAdapter, strings.Split(a, b))
				}))),
		cel.Function("join",
			cel.Overload("join_list_string", []*cel.Type{cel.ListType(cel.DynType), cel.StringType}, cel.StringType,
				cel.BinaryBinding(fnJoin))),
		cel.Function("coalesce",
			cel.Overload("coalesce_dyn_dyn", []*cel.Type{cel.DynType, cel.DynType}, cel.DynType,
				cel.BinaryBinding(func(a, b ref.Val) ref.Val {
					if a == nil || a.Type() == types.NullType {
						return b
					}
					return a
				}))),
		cel.Function("keys",
			cel.Overload("keys_map", []*cel.Type{cel.MapType(cel.StringType, cel.DynType)}, cel.ListType(cel.StringType),
				cel.UnaryBinding(fnKeys))),
		cel.Function("jsonStringify",
			cel.Overload("jsonStringify_dyn", []*cel.Type{cel.DynType}, cel.StringType,
				cel.UnaryBinding(fnJSONStringify))),
	}
}

func fnLen(v ref.Val) ref.Val {
	if v == nil {
		return types.NewErr("len: nil")
	}
	if s, ok := v.(traits.Sizer); ok {
		return types.Int(int(s.Size().(types.Int)))
	}
	switch val := v.Value().(type) {
	case string:
		return types.Int(len(val))
	case []byte:
		return types.Int(len(val))
	}
	return types.NewErr("len: unsupported type %s", v.Type().TypeName())
}

func fnJoin(list, sep ref.Val) ref.Val {
	sp, ok := sep.Value().(string)
	if !ok {
		return types.NewErr("join: separator must be a string")
	}
	lister, ok := list.(traits.Lister)
	if !ok {
		return types.NewErr("join: first argument must be a list")
	}
	size := int(lister.Size().(types.Int))
	parts := make([]string, 0, size)
	it := lister.Iterator()
	for it.HasNext() == types.True {
		parts = append(parts, celValueToString(it.Next()))
	}
	return types.String(strings.Join(parts, sp))
}

func fnKeys(m ref.Val) ref.Val {
	mapper, ok := m.(traits.Mapper)
	if !ok {
		return types.NewErr("keys: argument must be a map")
	}
	keys := make([]string, 0, int(mapper.Size().(types.Int)))
	it := mapper.Iterator()
	for it.HasNext() == types.True {
		k := it.Next()
		keys = append(keys, fmt.Sprint(refToNative(k)))
	}
	slices.Sort(keys)
	return types.NewStringList(types.DefaultTypeAdapter, keys)
}

func fnJSONStringify(v ref.Val) ref.Val {
	native := refToNative(v)
	b, err := dsl.CanonicalizeJSON(native)
	if err != nil {
		return types.NewErr("jsonStringify: %v", err)
	}
	return types.String(string(b))
}

func celValueToString(v ref.Val) string {
	switch native := refToNative(v).(type) {
	case nil:
		return ""
	case string:
		return native
	case bool:
		return fmt.Sprintf("%t", native)
	case int64:
		return fmt.Sprintf("%d", native)
	case float64:
		return strconv.FormatFloat(native, 'g', -1, 64)
	case int:
		return fmt.Sprintf("%d", native)
	default:
		if b, err := dsl.CanonicalizeJSON(native); err == nil {
			return string(b)
		}
		return fmt.Sprint(native)
	}
}

// refToNative recursively converts CEL values into plain Go values, resolving
// maps to map[string]any and lists to []any for deterministic serialization.
func refToNative(v ref.Val) any {
	if v == nil {
		return nil
	}
	if v.Type() == types.NullType {
		return nil
	}
	switch raw := v.Value().(type) {
	case map[ref.Val]ref.Val:
		out := make(map[string]any, len(raw))
		for k, val := range raw {
			out[fmt.Sprint(refToNative(k))] = refToNative(val)
		}
		return out
	case []ref.Val:
		out := make([]any, len(raw))
		for i := range raw {
			out[i] = refToNative(raw[i])
		}
		return out
	case ref.Val:
		return refToNative(raw)
	default:
		return raw
	}
}
