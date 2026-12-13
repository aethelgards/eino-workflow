package validator

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/aethelgards/eino-workflow/pkg/dsl"
)

const exampleDSL = `{
  "schemaVersion": "1.0",
  "meta": {
    "name": "review-and-verify",
    "description": "多维度并行审查 diff",
    "phases": [
      { "title": "Review", "detail": "按维度并行扫描" },
      { "title": "Verify", "detail": "三视角证伪" }
    ]
  },
  "vars": {
    "dimensions": [
      { "key": "correctness", "focus": "边界条件" },
      { "key": "security", "focus": "越权与注入" }
    ]
  },
  "nodes": [
    {
      "id": "review_pipeline",
      "type": "pipeline",
      "config": {
        "itemsExpr": "vars.dimensions",
        "stages": [
          {
            "id": "scan",
            "type": "agent",
            "phase": "Review",
            "labelExpr": "'review:' + item.key",
            "promptTemplate": "审查 {{args.diffSummary}}，重点 {{item.focus}}",
            "outputSchema": {
              "type": "object",
              "required": ["findings"],
              "properties": {
                "findings": {
                  "type": "array",
                  "items": {
                    "type": "object",
                    "required": ["file", "line", "title"],
                    "properties": {
                      "file": { "type": "string" },
                      "line": { "type": "integer" },
                      "title": { "type": "string" }
                    }
                  }
                }
              }
            }
          },
          {
            "id": "verify_each",
            "type": "parallel",
            "config": {
              "mode": "dynamic",
              "itemsExpr": "prev.findings",
              "task": {
                "type": "agent",
                "phase": "Verify",
                "labelExpr": "'verify:' + item.file",
                "promptTemplate": "证伪 {{item.title}}",
                "outputSchema": {
                  "type": "object",
                  "required": ["refuted", "reason"],
                  "properties": {
                    "refuted": { "type": "boolean" },
                    "reason": { "type": "string" }
                  }
                }
              }
            }
          }
        ]
      }
    },
    {
      "id": "collect_confirmed",
      "type": "transform",
      "config": {
        "ops": [
          { "op": "flatten", "from": "nodes.review_pipeline.output", "as": "allVerdicts" },
          { "op": "filter", "from": "vars.allVerdicts", "expr": "item != null && !item.refuted", "as": "confirmed" }
        ]
      }
    }
  ],
  "edges": [
    { "from": "START", "to": "review_pipeline" },
    { "from": "review_pipeline", "to": "collect_confirmed" },
    { "from": "collect_confirmed", "to": "END" }
  ],
  "output": {
    "confirmedFindings": "vars.confirmed"
  }
}`

func hasCode(err error, code dsl.ErrorCode) bool {
	if err == nil {
		return false
	}
	if me, ok := errors.AsType[*dsl.MultiError](err); ok {
		for _, e := range me.Errors {
			if e.Code == code {
				return true
			}
		}
	}
	if ve, ok := errors.AsType[*dsl.ValidationError](err); ok {
		return ve.Code == code
	}
	return false
}

func TestValidateExample(t *testing.T) {
	wf, err := ValidateDSL([]byte(exampleDSL))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if wf.CanonicalHash == "" {
		t.Fatal("expected non-empty canonical hash")
	}
	if len(wf.NormalizedOutputSchemas) != 2 {
		t.Fatalf("expected 2 normalized output schemas, got %d", len(wf.NormalizedOutputSchemas))
	}
	if _, ok := wf.NodeIndex["review_pipeline"]; !ok {
		t.Fatal("missing review_pipeline in node index")
	}
}

func minimalDSL(nodes, edges string) string {
	return fmt.Sprintf(`{"schemaVersion":"1.0","meta":{"name":"w"},"nodes":[%s],"edges":[%s],"output":{"x":"args.y"}}`, nodes, edges)
}

func TestGuardErrors(t *testing.T) {
	if _, err := ValidateDSL(nil); !hasCode(err, dsl.ErrEmptyPayload) {
		t.Fatalf("want E1001, got %v", err)
	}

	tooBig := make([]byte, dsl.MaxDSLBytes+1)
	for i := range tooBig {
		tooBig[i] = ' '
	}
	if _, err := ValidateDSL(tooBig); !hasCode(err, dsl.ErrPayloadTooLarge) {
		t.Fatalf("want E1002, got %v", err)
	}

	dup := `{"schemaVersion":"1.0","meta":{"name":"w"},"nodes":[],"edges":[],"output":{},"vars":{"a":1,"a":2}}`
	if _, err := ValidateDSL([]byte(dup)); !hasCode(err, dsl.ErrDuplicateJSONKey) {
		t.Fatalf("want E1004, got %v", err)
	}

	proto := `{"schemaVersion":"1.0","meta":{"name":"w"},"nodes":[],"edges":[],"output":{},"vars":{"__proto__":{}}}`
	if _, err := ValidateDSL([]byte(proto)); !hasCode(err, dsl.ErrPrototypePollutionKey) {
		t.Fatalf("want E1005, got %v", err)
	}

	unknown := minimalDSL(
		`{"id":"a","type":"agent","config":{"promptTemplate":"x","bogusKey":1}}`,
		`{"from":"START","to":"a"},{"from":"a","to":"END"}`,
	)
	if _, err := ValidateDSL([]byte(unknown)); !hasCode(err, dsl.ErrUnknownField) {
		t.Fatalf("want E1006, got %v", err)
	}
}

func TestTopologyErrors(t *testing.T) {
	// Missing START edge.
	noStart := minimalDSL(
		`{"id":"a","type":"agent","config":{"promptTemplate":"x"}}`,
		`{"from":"a","to":"END"}`,
	)
	if _, err := ValidateDSL([]byte(noStart)); !hasCode(err, dsl.ErrMissingStartOrEndEdge) {
		t.Fatalf("want E1104, got %v", err)
	}

	// Unreachable orphan.
	orphan := minimalDSL(
		`{"id":"a","type":"agent","config":{"promptTemplate":"x"}},{"id":"orphan","type":"agent","config":{"promptTemplate":"x"}}`,
		`{"from":"START","to":"a"},{"from":"a","to":"END"}`,
	)
	if _, err := ValidateDSL([]byte(orphan)); !hasCode(err, dsl.ErrUnreachableOrDeadNode) {
		t.Fatalf("want E1106, got %v", err)
	}

	// Undeclared cycle.
	cycle := minimalDSL(
		`{"id":"a","type":"agent","config":{"promptTemplate":"x"}},{"id":"b","type":"agent","config":{"promptTemplate":"x"}}`,
		`{"from":"START","to":"a"},{"from":"a","to":"b"},{"from":"b","to":"a"},{"from":"b","to":"END"}`,
	)
	if _, err := ValidateDSL([]byte(cycle)); !hasCode(err, dsl.ErrUndeclaredCycle) {
		t.Fatalf("want E1107, got %v", err)
	}
}

func loopDSL(maxIter string) string {
	return minimalDSL(
		`{"id":"lp","type":"loop","config":{"conditionExpr":"loop.iteration < 3","bodyEntry":"body","bodyExit":"body","exitTarget":"END","maxIterations":`+maxIter+`}},{"id":"body","type":"agent","config":{"promptTemplate":"x"}}`,
		`{"from":"START","to":"lp"}`,
	)
}

func TestLoopValidation(t *testing.T) {
	if _, err := ValidateDSL([]byte(loopDSL("5"))); err != nil {
		t.Fatalf("valid loop should pass: %v", err)
	}
	if _, err := ValidateDSL([]byte(loopDSL("0"))); !hasCode(err, dsl.ErrLoopMissingMaxIterations) {
		t.Fatalf("want E1109 for maxIterations=0, got %v", err)
	}
	if _, err := ValidateDSL([]byte(loopDSL("1500"))); !hasCode(err, dsl.ErrLoopMissingMaxIterations) {
		t.Fatalf("want E1109 for maxIterations=1500, got %v", err)
	}
}

func TestSubWorkflowSafety(t *testing.T) {
	sub := func(ref string) string {
		return minimalDSL(
			`{"id":"sub","type":"sub_workflow","config":{"workflowRef":"`+ref+`"}}`,
			`{"from":"START","to":"sub"},{"from":"sub","to":"END"}`,
		)
	}
	if _, err := ValidateDSL([]byte(sub("review-sub"))); err != nil {
		t.Fatalf("depth 0 subworkflow should pass: %v", err)
	}
	if _, err := ValidateDSLWithOptions([]byte(sub("review-sub")), WithNestingDepth(1)); !hasCode(err, dsl.ErrSubWorkflowNestingExceeded) {
		t.Fatalf("want E1112, got %v", err)
	}
	if _, err := ValidateDSL([]byte(sub("../../etc/passwd"))); !hasCode(err, dsl.ErrUnsafeWorkflowRef) {
		t.Fatalf("want E1113, got %v", err)
	}
}

func TestParallelFanoutCap(t *testing.T) {
	tasks := slices.Repeat([]string{`{"type":"agent","promptTemplate":"x"}`}, 4097)
	node := `{"id":"p","type":"parallel","config":{"mode":"static","tasks":[` + strings.Join(tasks, ",") + `]}}`
	raw := minimalDSL(node, `{"from":"START","to":"p"},{"from":"p","to":"END"}`)
	if _, err := ValidateDSL([]byte(raw)); !hasCode(err, dsl.ErrStaticFanoutCapExceeded) {
		t.Fatalf("want E1110, got %v", err)
	}
}

func TestSchemaPreflightErrors(t *testing.T) {
	cases := []struct {
		name   string
		schema string
		code   dsl.ErrorCode
	}{
		{"top-level-array", `{"type":"array","items":{"type":"string"}}`, dsl.ErrSchemaTopLevelNotObject},
		{"required-conflict", `{"type":"object","additionalProperties":false,"properties":{"a":{"type":"string"}},"required":["a","b"]}`, dsl.ErrSchemaRequiredConflict},
		{"numeric-invert", `{"type":"object","properties":{"x":{"type":"integer","minimum":10,"maximum":5}},"required":["x"]}`, dsl.ErrSchemaNumericRangeInvert},
		{"length-invert", `{"type":"object","properties":{"x":{"type":"string","minLength":20,"maxLength":10}},"required":["x"]}`, dsl.ErrSchemaLengthOrCardInvert},
		{"enum-conflict", `{"type":"object","properties":{"x":{"type":"integer","enum":["high","low"]}},"required":["x"]}`, dsl.ErrSchemaEnumOrConstConflict},
		{"allof-unsat", `{"type":"object","properties":{"x":{"allOf":[{"type":"string"},{"type":"integer"}]}},"required":["x"]}`, dsl.ErrSchemaCombinatorUnsat},
		{"bad-type", `{"type":"object","properties":{"x":{"type":"datetime"}},"required":["x"]}`, dsl.ErrSchemaInvalidTypeOrDepth},
		{"external-ref", `{"type":"object","properties":{"x":{"$ref":"http://evil/s.json"}},"required":["x"]}`, dsl.ErrSchemaRefCycleOrInvalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var schema map[string]any
			if err := json.Unmarshal([]byte(tc.schema), &schema); err != nil {
				t.Fatal(err)
			}
			err := CheckSchemaSatisfiability(schema)
			if !hasCode(err, tc.code) {
				t.Fatalf("want %s, got %v", tc.code, err)
			}
		})
	}
}

func TestSchemaRefCycles(t *testing.T) {
	cyclic := `{
      "type":"object",
      "$defs":{"Node":{"type":"object","properties":{"next":{"$ref":"#/$defs/Node"}},"required":["next"]}},
      "properties":{"n":{"$ref":"#/$defs/Node"}},"required":["n"]
    }`
	var c map[string]any
	if err := json.Unmarshal([]byte(cyclic), &c); err != nil {
		t.Fatal(err)
	}
	if err := CheckSchemaSatisfiability(c); !hasCode(err, dsl.ErrSchemaRefCycleOrInvalid) {
		t.Fatalf("want E1206 for mandatory cycle, got %v", err)
	}

	optional := `{
      "type":"object",
      "$defs":{"Tree":{"type":"object","properties":{"children":{"type":"array","items":{"$ref":"#/$defs/Tree"}}}}},
      "properties":{"tree":{"$ref":"#/$defs/Tree"}},"required":["tree"]
    }`
	var o map[string]any
	if err := json.Unmarshal([]byte(optional), &o); err != nil {
		t.Fatal(err)
	}
	if err := CheckSchemaSatisfiability(o); err != nil {
		t.Fatalf("optional tree recursion must be valid, got %v", err)
	}
}

func TestCELStageErrors(t *testing.T) {
	// Non-bool branch condition.
	nonBool := minimalDSL(
		`{"id":"b","type":"branch","config":{"cases":[{"conditionExpr":"\"hello\"","target":"a"}],"defaultTarget":"END"}},{"id":"a","type":"agent","config":{"promptTemplate":"x"}}`,
		`{"from":"START","to":"b"},{"from":"a","to":"END"}`,
	)
	if _, err := ValidateDSL([]byte(nonBool)); !hasCode(err, dsl.ErrCELConditionNotBool) {
		t.Fatalf("want E1307, got %v", err)
	}

	// Unknown node reference.
	badRef := minimalDSL(
		`{"id":"a","type":"agent","config":{"promptTemplate":"{{ nodes.ghost.output }}"}}`,
		`{"from":"START","to":"a"},{"from":"a","to":"END"}`,
	)
	if _, err := ValidateDSL([]byte(badRef)); !hasCode(err, dsl.ErrCELUnknownNodeRef) {
		t.Fatalf("want E1306, got %v", err)
	}

	// Out-of-scope item at global node.
	scope := minimalDSL(
		`{"id":"a","type":"agent","config":{"promptTemplate":"{{ item.x }}"}}`,
		`{"from":"START","to":"a"},{"from":"a","to":"END"}`,
	)
	if _, err := ValidateDSL([]byte(scope)); !hasCode(err, dsl.ErrCELSyntaxOrType) {
		t.Fatalf("want E1301 for out-of-scope item, got %v", err)
	}
}

func TestGuardDepthAndTrailing(t *testing.T) {
	deep := `{"vars":{"a":` + strings.Repeat("[", 70) + strings.Repeat("]", 70) + `},"schemaVersion":"1.0","meta":{"name":"w"},"nodes":[],"edges":[],"output":{}}`
	if _, err := ValidateDSL([]byte(deep)); !hasCode(err, dsl.ErrJSONDepthExceeded) {
		t.Fatalf("want E1007, got %v", err)
	}

	trailing := exampleDSL + `{"evil":1}`
	if _, err := ValidateDSL([]byte(trailing)); !hasCode(err, dsl.ErrInvalidUTF8OrJSON) {
		t.Fatalf("want E1003 for trailing tokens, got %v", err)
	}
}

func TestVersionAndLimits(t *testing.T) {
	badVersion := `{"schemaVersion":"2.0","meta":{"name":"w"},"nodes":[],"edges":[],"output":{}}`
	if _, err := ValidateDSL([]byte(badVersion)); !hasCode(err, dsl.ErrUnsupportedVersion) {
		t.Fatalf("want E1101, got %v", err)
	}

	badLimit := minimalDSLWithLimits(`{"maxTotalAgents":1001}`)
	if _, err := ValidateDSL([]byte(badLimit)); !hasCode(err, dsl.ErrInvalidLimits) {
		t.Fatalf("want E1108, got %v", err)
	}
}

func minimalDSLWithLimits(limits string) string {
	return `{"schemaVersion":"1.0","meta":{"name":"w"},"limits":` + limits + `,"nodes":[{"id":"a","type":"agent","config":{"promptTemplate":"x"}}],"edges":[{"from":"START","to":"a"},{"from":"a","to":"END"}],"output":{"x":"args.y"}}`
}
