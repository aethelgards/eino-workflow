package validator

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/aethelgards/eino-workflow/pkg/dsl"
)

const maxSchemaDepth = 32

var validSchemaTypes = map[string]struct{}{
	"object": {}, "array": {}, "string": {}, "number": {},
	"integer": {}, "boolean": {}, "null": {},
}

// CheckSchemaSatisfiability performs R1-R8 structural inconsistency preflight
// plus three-color mandatory-$ref cycle detection on a JSON schema.
func CheckSchemaSatisfiability(schema map[string]any) error {
	if schema == nil {
		return schemaErr(dsl.ErrSchemaTopLevelNotObject, "", "schema must be a JSON object")
	}
	typ, _ := schema["type"].(string)
	if typ != "object" {
		return schemaErr(dsl.ErrSchemaTopLevelNotObject, "type",
			"top-level schema type must be \"object\", got %q", typ)
	}
	props, ok := schema["properties"].(map[string]any)
	if !ok || len(props) == 0 {
		return schemaErr(dsl.ErrSchemaTopLevelNotObject, "properties",
			"top-level schema must declare a non-empty properties object")
	}

	v := &schemaValidator{root: schema}
	if err := v.validate(schema, "", 0, map[string]bool{}); err != nil {
		return err
	}
	if err := v.checkRefCycles(); err != nil {
		return err
	}
	return nil
}

type schemaValidator struct {
	root map[string]any
}

func schemaErr(code dsl.ErrorCode, path, format string, args ...any) error {
	return &dsl.ValidationError{
		Code:    code,
		Path:    path,
		Message: fmt.Sprintf(format, args...),
	}
}

func joinPath(base, seg string) string {
	if base == "" {
		return seg
	}
	if seg == "" {
		return base
	}
	return base + "." + seg
}

func (v *schemaValidator) fail(code dsl.ErrorCode, path, format string, args ...any) error {
	return schemaErr(code, path, format, args...)
}

func (v *schemaValidator) validate(node map[string]any, path string, depth int, refStack map[string]bool) error {
	if depth > maxSchemaDepth {
		return v.fail(dsl.ErrSchemaInvalidTypeOrDepth, path, "schema nesting depth exceeds %d", maxSchemaDepth)
	}
	if node == nil {
		return nil
	}

	// R8: type validity.
	types := typeSet(node["type"])
	if _, present := node["type"]; present {
		if types == nil || len(types) == 0 {
			return v.fail(dsl.ErrSchemaInvalidTypeOrDepth, joinPath(path, "type"), "invalid type declaration")
		}
		for t := range types {
			if _, ok := validSchemaTypes[t]; !ok {
				return v.fail(dsl.ErrSchemaInvalidTypeOrDepth, joinPath(path, "type"), "invalid schema type %q", t)
			}
		}
	}

	// R6: $ref resolution (external refs are forbidden).
	if ref, ok := node["$ref"].(string); ok {
		if !strings.HasPrefix(ref, "#/") {
			return v.fail(dsl.ErrSchemaRefCycleOrInvalid, joinPath(path, "$ref"),
				"only local JSON Pointer refs are allowed, got %q", ref)
		}
		target, ok := resolveJSONPointer(v.root, ref)
		if !ok {
			return v.fail(dsl.ErrSchemaRefCycleOrInvalid, joinPath(path, "$ref"),
				"$ref target %q does not exist", ref)
		}
		tm, ok := target.(map[string]any)
		if !ok {
			return v.fail(dsl.ErrSchemaRefCycleOrInvalid, joinPath(path, "$ref"),
				"$ref target %q is not a schema object", ref)
		}
		if !refStack[ref] {
			refStack[ref] = true
			err := v.validate(tm, path, depth+1, refStack)
			delete(refStack, ref)
			if err != nil {
				return err
			}
		}
	}

	if err := v.checkRequiredAndAdditional(node, types, path); err != nil {
		return err
	}
	if err := v.checkNumeric(node, types, path); err != nil {
		return err
	}
	if err := v.checkLengths(node, types, path); err != nil {
		return err
	}
	if err := v.checkEnumConst(node, path); err != nil {
		return err
	}
	if err := v.checkCombinators(node, path, depth, refStack); err != nil {
		return err
	}

	// Recurse into child schemas.
	if props, ok := node["properties"].(map[string]any); ok {
		for _, name := range sortedKeys(props) {
			child, ok := props[name].(map[string]any)
			if !ok {
				return v.fail(dsl.ErrSchemaInvalidTypeOrDepth, joinPath(path, "properties."+name), "property schema must be an object")
			}
			if err := v.validate(child, joinPath(path, "properties."+name), depth+1, refStack); err != nil {
				return err
			}
		}
	}
	if pat, ok := node["patternProperties"].(map[string]any); ok {
		for _, name := range sortedKeys(pat) {
			child, ok := pat[name].(map[string]any)
			if !ok {
				return v.fail(dsl.ErrSchemaInvalidTypeOrDepth, joinPath(path, "patternProperties."+name), "pattern schema must be an object")
			}
			if err := v.validate(child, joinPath(path, "patternProperties."+name), depth+1, refStack); err != nil {
				return err
			}
		}
	}
	if items, ok := node["items"]; ok {
		switch it := items.(type) {
		case map[string]any:
			if err := v.validate(it, joinPath(path, "items"), depth+1, refStack); err != nil {
				return err
			}
		case []any:
			if len(it) == 0 {
				return v.fail(dsl.ErrSchemaInvalidTypeOrDepth, joinPath(path, "items"), "items array must not be empty")
			}
			for i, e := range it {
				em, ok := e.(map[string]any)
				if !ok {
					return v.fail(dsl.ErrSchemaInvalidTypeOrDepth, joinPath(path, fmt.Sprintf("items[%d]", i)), "items entry must be an object")
				}
				if err := v.validate(em, joinPath(path, fmt.Sprintf("items[%d]", i)), depth+1, refStack); err != nil {
					return err
				}
			}
		default:
			return v.fail(dsl.ErrSchemaInvalidTypeOrDepth, joinPath(path, "items"), "items must be an object or array")
		}
	}
	if ap, ok := node["additionalProperties"].(map[string]any); ok {
		if err := v.validate(ap, joinPath(path, "additionalProperties"), depth+1, refStack); err != nil {
			return err
		}
	}

	// Validate reusable definitions too, so structural errors never hide.
	for _, key := range []string{"$defs", "definitions"} {
		if defs, ok := node[key].(map[string]any); ok {
			for _, name := range sortedKeys(defs) {
				child, ok := defs[name].(map[string]any)
				if !ok {
					return v.fail(dsl.ErrSchemaInvalidTypeOrDepth, joinPath(path, key+"."+name), "definition must be an object")
				}
				if err := v.validate(child, joinPath(path, key+"."+name), depth+1, refStack); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (v *schemaValidator) checkRequiredAndAdditional(node map[string]any, types map[string]struct{}, path string) error {
	raw, present := node["required"]
	var required []string
	if present {
		arr, ok := raw.([]any)
		if !ok {
			return v.fail(dsl.ErrSchemaRequiredConflict, joinPath(path, "required"), "required must be an array")
		}
		seen := map[string]bool{}
		for i, e := range arr {
			s, ok := e.(string)
			if !ok {
				return v.fail(dsl.ErrSchemaRequiredConflict, joinPath(path, fmt.Sprintf("required[%d]", i)), "required entry must be a string")
			}
			if seen[s] {
				return v.fail(dsl.ErrSchemaRequiredConflict, joinPath(path, fmt.Sprintf("required[%d]", i)), "duplicate required entry %q", s)
			}
			seen[s] = true
			required = append(required, s)
		}
	}

	if add, ok := node["additionalProperties"].(bool); ok && !add {
		props, _ := node["properties"].(map[string]any)
		pats, _ := node["patternProperties"].(map[string]any)
		for _, r := range required {
			if _, defined := props[r]; defined {
				continue
			}
			if matchesAnyPattern(r, pats) {
				continue
			}
			return v.fail(dsl.ErrSchemaRequiredConflict, joinPath(path, "required"),
				"required field %q has no matching property while additionalProperties is false", r)
		}
	}
	return nil
}

func (v *schemaValidator) checkNumeric(node map[string]any, types map[string]struct{}, path string) error {
	if types != nil {
		if _, isNum := types["number"]; !isNum {
			if _, isInt := types["integer"]; !isInt {
				return nil
			}
		}
	} else {
		return nil
	}

	min, hasMin := getNum(node["minimum"])
	max, hasMax := getNum(node["maximum"])
	exMin, hasExMin := getNum(node["exclusiveMinimum"])
	exMax, hasExMax := getNum(node["exclusiveMaximum"])

	if hasMin && hasMax && min > max {
		return v.fail(dsl.ErrSchemaNumericRangeInvert, joinPath(path, "minimum"), "minimum (%v) > maximum (%v)", min, max)
	}
	if hasExMin && hasExMax && exMin >= exMax {
		return v.fail(dsl.ErrSchemaNumericRangeInvert, joinPath(path, "exclusiveMinimum"), "exclusiveMinimum (%v) >= exclusiveMaximum (%v)", exMin, exMax)
	}
	if hasMin && hasExMax && min >= exMax {
		return v.fail(dsl.ErrSchemaNumericRangeInvert, joinPath(path, "minimum"), "minimum (%v) >= exclusiveMaximum (%v)", min, exMax)
	}
	if hasExMin && hasMax && exMin >= max {
		return v.fail(dsl.ErrSchemaNumericRangeInvert, joinPath(path, "exclusiveMinimum"), "exclusiveMinimum (%v) >= maximum (%v)", exMin, max)
	}
	if mo, ok := getNum(node["multipleOf"]); ok && mo <= 0 {
		return v.fail(dsl.ErrSchemaNumericRangeInvert, joinPath(path, "multipleOf"), "multipleOf must be > 0")
	}

	if _, isInt := types["integer"]; isInt && !containsNonInt(types) {
		lo := math.Inf(-1)
		hi := math.Inf(1)
		if hasMin {
			lo = math.Max(lo, math.Ceil(min))
		}
		if hasExMin {
			lo = math.Max(lo, math.Floor(exMin)+1)
		}
		if hasMax {
			hi = math.Min(hi, math.Floor(max))
		}
		if hasExMax {
			hi = math.Min(hi, math.Ceil(exMax)-1)
		}
		if lo > hi {
			return v.fail(dsl.ErrSchemaNumericRangeInvert, joinPath(path, "type"), "no integer value satisfies the configured bounds")
		}
	}
	return nil
}

func containsNonInt(types map[string]struct{}) bool {
	for t := range types {
		if t != "integer" && t != "null" {
			return true
		}
	}
	return false
}

func (v *schemaValidator) checkLengths(node map[string]any, types map[string]struct{}, path string) error {
	if types != nil {
		if _, ok := types["string"]; ok {
			minLen, hasMin := getNum(node["minLength"])
			maxLen, hasMax := getNum(node["maxLength"])
			if hasMin && minLen < 0 {
				return v.fail(dsl.ErrSchemaLengthOrCardInvert, joinPath(path, "minLength"), "minLength must be >= 0")
			}
			if hasMin && hasMax && minLen > maxLen {
				return v.fail(dsl.ErrSchemaLengthOrCardInvert, joinPath(path, "minLength"), "minLength (%v) > maxLength (%v)", minLen, maxLen)
			}
			if pat, ok := node["pattern"].(string); ok {
				if _, err := regexp.Compile(pat); err != nil {
					return v.fail(dsl.ErrSchemaLengthOrCardInvert, joinPath(path, "pattern"), "invalid regex pattern: %v", err)
				}
			}
		}
		if _, ok := types["array"]; ok {
			minItems, hasMin := getNum(node["minItems"])
			maxItems, hasMax := getNum(node["maxItems"])
			if hasMin && minItems < 0 {
				return v.fail(dsl.ErrSchemaLengthOrCardInvert, joinPath(path, "minItems"), "minItems must be >= 0")
			}
			if hasMin && hasMax && minItems > maxItems {
				return v.fail(dsl.ErrSchemaLengthOrCardInvert, joinPath(path, "minItems"), "minItems (%v) > maxItems (%v)", minItems, maxItems)
			}
			if unique, _ := node["uniqueItems"].(bool); unique {
				if en, ok := node["enum"].([]any); ok && hasMin && int(minItems) > len(en) {
					return v.fail(dsl.ErrSchemaLengthOrCardInvert, joinPath(path, "minItems"), "uniqueItems minItems (%v) exceeds enum size %d", minItems, len(en))
				}
			}
		}
		if _, ok := types["object"]; ok {
			minProps, hasMin := getNum(node["minProperties"])
			maxProps, hasMax := getNum(node["maxProperties"])
			if hasMin && minProps < 0 {
				return v.fail(dsl.ErrSchemaLengthOrCardInvert, joinPath(path, "minProperties"), "minProperties must be >= 0")
			}
			if hasMin && hasMax && minProps > maxProps {
				return v.fail(dsl.ErrSchemaLengthOrCardInvert, joinPath(path, "minProperties"), "minProperties (%v) > maxProperties (%v)", minProps, maxProps)
			}
			if req, ok := node["required"].([]any); ok && hasMax && maxProps < float64(len(req)) {
				return v.fail(dsl.ErrSchemaLengthOrCardInvert, joinPath(path, "maxProperties"), "maxProperties (%v) < len(required) %d", maxProps, len(req))
			}
			if add, ok := node["additionalProperties"].(bool); ok && !add {
				props, _ := node["properties"].(map[string]any)
				pats, _ := node["patternProperties"].(map[string]any)
				if len(pats) == 0 && hasMin && minProps > float64(len(props)) {
					return v.fail(dsl.ErrSchemaLengthOrCardInvert, joinPath(path, "minProperties"), "minProperties (%v) exceeds declared properties %d with additionalProperties=false", minProps, len(props))
				}
			}
		}
	}
	return nil
}

func (v *schemaValidator) checkEnumConst(node map[string]any, path string) error {
	enumRaw, hasEnum := node["enum"]
	var enumVals []any
	if hasEnum {
		arr, ok := enumRaw.([]any)
		if !ok || len(arr) == 0 {
			return v.fail(dsl.ErrSchemaEnumOrConstConflict, joinPath(path, "enum"), "enum must be a non-empty array")
		}
		enumVals = arr
		anyOK := false
		for _, e := range arr {
			if elementSatisfies(node, e) {
				anyOK = true
				break
			}
		}
		if !anyOK {
			return v.fail(dsl.ErrSchemaEnumOrConstConflict, joinPath(path, "enum"), "no enum value satisfies the declared type/constraints")
		}
	}

	if constRaw, hasConst := node["const"]; hasConst {
		if !elementSatisfies(node, constRaw) {
			return v.fail(dsl.ErrSchemaEnumOrConstConflict, joinPath(path, "const"), "const value is incompatible with the declared constraints")
		}
		if hasEnum {
			found := false
			for _, e := range enumVals {
				if jsonEqual(e, constRaw) {
					found = true
					break
				}
			}
			if !found {
				return v.fail(dsl.ErrSchemaEnumOrConstConflict, joinPath(path, "const"), "const value is not a member of enum")
			}
		}
	}
	return nil
}

func (v *schemaValidator) checkCombinators(node map[string]any, path string, depth int, refStack map[string]bool) error {
	if allOf, ok := node["allOf"]; ok {
		arr, ok := allOf.([]any)
		if !ok || len(arr) == 0 {
			return v.fail(dsl.ErrSchemaCombinatorUnsat, joinPath(path, "allOf"), "allOf must be a non-empty array")
		}
		typeSets := make([]map[string]struct{}, 0, len(arr))
		lower := math.Inf(-1)
		upper := math.Inf(1)
		for i, e := range arr {
			em, ok := e.(map[string]any)
			if !ok {
				return v.fail(dsl.ErrSchemaCombinatorUnsat, joinPath(path, fmt.Sprintf("allOf[%d]", i)), "allOf entry must be an object")
			}
			if err := v.validate(em, joinPath(path, fmt.Sprintf("allOf[%d]", i)), depth+1, refStack); err != nil {
				return err
			}
			if ts := typeSet(em["type"]); len(ts) > 0 {
				typeSets = append(typeSets, ts)
			}
			if n, ok := getNum(em["minimum"]); ok {
				lower = max(lower, n)
			}
			if n, ok := getNum(em["maximum"]); ok {
				upper = min(upper, n)
			}
		}
		if len(typeSets) >= 2 && len(intersectTypeSets(typeSets)) == 0 {
			return v.fail(dsl.ErrSchemaCombinatorUnsat, joinPath(path, "allOf"), "allOf branches have disjoint types")
		}
		if lower > upper {
			return v.fail(dsl.ErrSchemaCombinatorUnsat, joinPath(path, "allOf"), "allOf merged bounds are inverted")
		}
	}

	for _, key := range []string{"anyOf", "oneOf"} {
		raw, ok := node[key]
		if !ok {
			continue
		}
		arr, ok := raw.([]any)
		if !ok || len(arr) == 0 {
			return v.fail(dsl.ErrSchemaCombinatorUnsat, joinPath(path, key), "%s must be a non-empty array", key)
		}
		for i, e := range arr {
			em, ok := e.(map[string]any)
			if !ok {
				return v.fail(dsl.ErrSchemaCombinatorUnsat, joinPath(path, fmt.Sprintf("%s[%d]", key, i)), "%s entry must be an object", key)
			}
			if err := v.validate(em, joinPath(path, fmt.Sprintf("%s[%d]", key, i)), depth+1, refStack); err != nil {
				return err
			}
		}
	}

	if notRaw, ok := node["not"]; ok {
		notMap, ok := notRaw.(map[string]any)
		if !ok {
			return v.fail(dsl.ErrSchemaCombinatorUnsat, joinPath(path, "not"), "not must be an object")
		}
		nodeTypes := typeSet(node["type"])
		notTypes := typeSet(notMap["type"])
		if len(nodeTypes) == 1 && len(notTypes) == 1 {
			for t := range nodeTypes {
				if _, same := notTypes[t]; same {
					return v.fail(dsl.ErrSchemaCombinatorUnsat, joinPath(path, "not"), "not fully negates the only allowed type %q", t)
				}
			}
		}
		if err := v.validate(notMap, joinPath(path, "not"), depth+1, refStack); err != nil {
			return err
		}
	}
	return nil
}

// checkRefCycles runs three-color DFS over mandatory edges only.
func (v *schemaValidator) checkRefCycles() error {
	refs := map[string]struct{}{}
	collectRefs(v.root, refs)
	for _, ref := range slices.Sorted(maps.Keys(refs)) {
		color := map[string]int{}
		cyclic, err := v.mandatoryCycle(ref, color)
		if err != nil {
			return err
		}
		if cyclic {
			return &dsl.ValidationError{
				Code:    dsl.ErrSchemaRefCycleOrInvalid,
				Message: fmt.Sprintf("infinite $ref cycle through mandatory edges at %q", ref),
			}
		}
	}
	return nil
}

func (v *schemaValidator) mandatoryCycle(ref string, color map[string]int) (bool, error) {
	switch color[ref] {
	case 1:
		return true, nil
	case 2:
		return false, nil
	}
	target, ok := resolveJSONPointer(v.root, ref)
	if !ok {
		return false, &dsl.ValidationError{Code: dsl.ErrSchemaRefCycleOrInvalid, Message: fmt.Sprintf("$ref target %q does not exist", ref)}
	}
	tm, ok := target.(map[string]any)
	if !ok {
		return false, &dsl.ValidationError{Code: dsl.ErrSchemaRefCycleOrInvalid, Message: fmt.Sprintf("$ref target %q is not an object", ref)}
	}
	color[ref] = 1
	cyclic, err := v.nodeMandatoryCycle(tm, color)
	color[ref] = 2
	return cyclic, err
}

func (v *schemaValidator) nodeMandatoryCycle(node map[string]any, color map[string]int) (bool, error) {
	if node == nil {
		return false, nil
	}
	if ref, ok := node["$ref"].(string); ok {
		if !strings.HasPrefix(ref, "#/") {
			return false, &dsl.ValidationError{Code: dsl.ErrSchemaRefCycleOrInvalid, Message: "external $ref is not allowed"}
		}
		return v.mandatoryCycle(ref, color)
	}
	required := requiredSet(node)
	if props, ok := node["properties"].(map[string]any); ok {
		for _, name := range sortedKeys(props) {
			if !required[name] {
				continue
			}
			pm, ok := props[name].(map[string]any)
			if !ok {
				continue
			}
			if c, err := v.nodeMandatoryCycle(pm, color); err != nil || c {
				return c, err
			}
		}
	}
	if items, ok := node["items"].(map[string]any); ok {
		if mi, ok := getNum(node["minItems"]); ok && mi >= 1 {
			if c, err := v.nodeMandatoryCycle(items, color); err != nil || c {
				return c, err
			}
		}
	}
	if allOf, ok := node["allOf"].([]any); ok {
		for _, e := range allOf {
			if em, ok := e.(map[string]any); ok {
				if c, err := v.nodeMandatoryCycle(em, color); err != nil || c {
					return c, err
				}
			}
		}
	}
	for _, key := range []string{"anyOf", "oneOf"} {
		arr, ok := node[key].([]any)
		if !ok || len(arr) == 0 {
			continue
		}
		allCyclic := true
		for _, e := range arr {
			em, ok := e.(map[string]any)
			if !ok {
				allCyclic = false
				break
			}
			c, err := v.nodeMandatoryCycle(em, color)
			if err != nil {
				return false, err
			}
			if !c {
				allCyclic = false
				break
			}
		}
		if allCyclic {
			return true, nil
		}
	}
	return false, nil
}

func collectRefs(node any, out map[string]struct{}) {
	switch n := node.(type) {
	case map[string]any:
		if ref, ok := n["$ref"].(string); ok && strings.HasPrefix(ref, "#/") {
			out[ref] = struct{}{}
		}
		for _, v := range n {
			collectRefs(v, out)
		}
	case []any:
		for _, e := range n {
			collectRefs(e, out)
		}
	}
}

func resolveJSONPointer(root any, ref string) (any, bool) {
	rest, ok := strings.CutPrefix(ref, "#/")
	if !ok {
		return nil, false
	}
	cur := root
	for _, raw := range strings.Split(rest, "/") {
		part := strings.ReplaceAll(strings.ReplaceAll(raw, "~1", "/"), "~0", "~")
		switch n := cur.(type) {
		case map[string]any:
			v, ok := n[part]
			if !ok {
				return nil, false
			}
			cur = v
		case []any:
			idx, err := strconv.Atoi(part)
			if err != nil || idx < 0 || idx >= len(n) {
				return nil, false
			}
			cur = n[idx]
		default:
			return nil, false
		}
	}
	return cur, true
}

func typeSet(raw any) map[string]struct{} {
	switch t := raw.(type) {
	case string:
		return map[string]struct{}{t: {}}
	case []any:
		out := make(map[string]struct{}, len(t))
		for _, e := range t {
			s, ok := e.(string)
			if !ok {
				return nil
			}
			out[s] = struct{}{}
		}
		return out
	case nil:
		return nil
	default:
		return nil
	}
}

func intersectTypeSets(sets []map[string]struct{}) map[string]struct{} {
	if len(sets) == 0 {
		return nil
	}
	out := map[string]struct{}{}
	for t := range sets[0] {
		present := true
		for _, s := range sets[1:] {
			if _, ok := s[t]; !ok {
				present = false
				break
			}
		}
		if present {
			out[t] = struct{}{}
		}
	}
	return out
}

func requiredSet(node map[string]any) map[string]bool {
	out := map[string]bool{}
	if arr, ok := node["required"].([]any); ok {
		for _, e := range arr {
			if s, ok := e.(string); ok {
				out[s] = true
			}
		}
	}
	return out
}

func matchesAnyPattern(name string, patterns map[string]any) bool {
	for pat := range patterns {
		re, err := regexp.Compile(pat)
		if err == nil && re.MatchString(name) {
			return true
		}
	}
	return false
}

func getNum(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case int32:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func jsonTypeOf(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case string:
		return "string"
	case float64, float32, int, int64, int32, json.Number:
		if f, ok := getNum(x); ok && math.Trunc(f) == f {
			return "integer-compatible"
		}
		return "number"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	default:
		return "unknown"
	}
}

func elementSatisfies(node map[string]any, val any) bool {
	types := typeSet(node["type"])
	if len(types) > 0 {
		matched := false
		for t := range types {
			if valueMatchesType(t, val) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	if f, ok := getNum(val); ok {
		if min, ok := getNum(node["minimum"]); ok && f < min {
			return false
		}
		if max, ok := getNum(node["maximum"]); ok && f > max {
			return false
		}
		if exMin, ok := getNum(node["exclusiveMinimum"]); ok && f <= exMin {
			return false
		}
		if exMax, ok := getNum(node["exclusiveMaximum"]); ok && f >= exMax {
			return false
		}
	}
	if s, ok := val.(string); ok {
		if min, ok := getNum(node["minLength"]); ok && float64(len([]rune(s))) < min {
			return false
		}
		if max, ok := getNum(node["maxLength"]); ok && float64(len([]rune(s))) > max {
			return false
		}
		if pat, ok := node["pattern"].(string); ok {
			re, err := regexp.Compile(pat)
			if err != nil || !re.MatchString(s) {
				return false
			}
		}
	}
	if arr, ok := val.([]any); ok {
		if min, ok := getNum(node["minItems"]); ok && float64(len(arr)) < min {
			return false
		}
		if max, ok := getNum(node["maxItems"]); ok && float64(len(arr)) > max {
			return false
		}
	}
	return true
}

func valueMatchesType(t string, val any) bool {
	switch t {
	case "null":
		return val == nil
	case "boolean":
		_, ok := val.(bool)
		return ok
	case "string":
		_, ok := val.(string)
		return ok
	case "number":
		_, ok := getNum(val)
		return ok
	case "integer":
		f, ok := getNum(val)
		return ok && math.Trunc(f) == f
	case "object":
		_, ok := val.(map[string]any)
		return ok
	case "array":
		_, ok := val.([]any)
		return ok
	default:
		return false
	}
}

func jsonEqual(a, b any) bool {
	ab, err1 := json.Marshal(a)
	bb, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && string(ab) == string(bb)
}

func sortedKeys(m map[string]any) []string {
	return slices.Sorted(maps.Keys(m))
}
