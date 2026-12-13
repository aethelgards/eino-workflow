package validator

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/aethelgards/eino-workflow/internal/expr"
	"github.com/aethelgards/eino-workflow/pkg/dsl"
)

// ValidateDSL runs the full five-stage pipeline with a default deterministic
// CEL engine.
func ValidateDSL(raw []byte) (*dsl.WorkflowDSL, error) {
	return ValidateDSLWithOptions(raw)
}

// ValidateDSLWithOptions runs the pipeline with custom options.
func ValidateDSLWithOptions(raw []byte, opts ...ValidateOption) (*dsl.WorkflowDSL, error) {
	engine, err := expr.NewEngine()
	if err != nil {
		return nil, err
	}
	return ValidateDSLWithEngine(raw, engine, opts...)
}

// ValidateDSLWithEngine reuses a caller-owned engine (and its shared cache).
func ValidateDSLWithEngine(raw []byte, engine *expr.Engine, opts ...ValidateOption) (*dsl.WorkflowDSL, error) {
	cfg := defaultConfig()
	for _, o := range opts {
		o(cfg)
	}
	if engine == nil {
		var err error
		engine, err = expr.NewEngine()
		if err != nil {
			return nil, err
		}
	}

	// Stage 1: size / lexical guards + strict decode (fail-fast).
	wf, err := runGuard(raw, cfg)
	if err != nil {
		return nil, err
	}

	// Stage 2: hydrate typed configs, then topology + semantics (aggregate).
	me := &dsl.MultiError{}
	hydrateConfigs(wf, me)
	if !me.Empty() {
		return nil, me
	}
	runSemantics(wf, cfg, me)
	runTopology(wf, me)

	// Stage 3: schema satisfiability preflight.
	runSchemaPreflight(wf, me)

	// Stage 4: CEL extraction, scope checking and precompilation.
	runCELStage(wf, engine, me)

	if !me.Empty() {
		return nil, me
	}

	// Stage 5: finalize immutable derived artifacts.
	if err := finalize(wf); err != nil {
		return nil, err
	}
	return wf, nil
}

func runSchemaPreflight(wf *dsl.WorkflowDSL, me *dsl.MultiError) {
	if len(wf.Inputs) > 0 {
		if err := CheckSchemaSatisfiability(wf.Inputs); err != nil {
			addSchemaErr(me, "$.inputs", err)
		}
	}
	for i := range wf.Nodes {
		walkNodeTree(&wf.Nodes[i], nodePath("$.nodes", &wf.Nodes[i], fmt.Sprintf("%d", i)), func(n *dsl.NodeSpec, path string) {
			switch c := n.Config.(type) {
			case dsl.AgentConfig:
				if len(c.OutputSchema) > 0 {
					if err := CheckSchemaSatisfiability(c.OutputSchema); err != nil {
						addSchemaErr(me, path+".outputSchema", err)
					}
				}
			case dsl.HumanGateConfig:
				if len(c.ApprovalSchema) > 0 {
					if err := CheckSchemaSatisfiability(c.ApprovalSchema); err != nil {
						addSchemaErr(me, path+".approvalSchema", err)
					}
				}
			}
		})
	}
}

func walkNodeTree(n *dsl.NodeSpec, path string, visit func(*dsl.NodeSpec, string)) {
	visit(n, path)
	switch c := n.Config.(type) {
	case dsl.ParallelConfig:
		if c.Task != nil {
			walkNodeTree(c.Task, path+".task", visit)
		}
		for i := range c.Tasks {
			child := &c.Tasks[i]
			cp := fmt.Sprintf("%s.tasks[%s]", path, child.ID)
			walkNodeTree(child, cp, visit)
		}
	case dsl.PipelineConfig:
		for i := range c.Stages {
			child := &c.Stages[i]
			cp := fmt.Sprintf("%s.stages[%s]", path, child.ID)
			walkNodeTree(child, cp, visit)
		}
	}
}

func addSchemaErr(me *dsl.MultiError, prefix string, err error) {
	if ve, ok := errors.AsType[*dsl.ValidationError](err); ok {
		me.Add(ve.PrependPath(prefix))
		return
	}
	me.Add(dsl.NewValidationError(dsl.ErrSchemaInvalidTypeOrDepth, prefix, "%v", err))
}

func finalize(wf *dsl.WorkflowDSL) error {
	wf.NodeIndex = make(map[string]int, len(wf.Nodes))
	for i := range wf.Nodes {
		wf.NodeIndex[wf.Nodes[i].ID] = i
	}

	wf.NormalizedOutputSchemas = make(map[string][]byte)
	for i := range wf.Nodes {
		collectOutputSchemas(&wf.Nodes[i], wf.Nodes[i].ID, wf.NormalizedOutputSchemas)
	}

	raw, err := json.Marshal(wf)
	if err != nil {
		return fmt.Errorf("finalize: marshal DSL: %w", err)
	}
	var generic any
	if err := json.Unmarshal(raw, &generic); err != nil {
		return fmt.Errorf("finalize: canonicalize DSL: %w", err)
	}
	hash, err := dsl.CanonicalHash(generic)
	if err != nil {
		return fmt.Errorf("finalize: hash DSL: %w", err)
	}
	wf.CanonicalHash = hash
	return nil
}

func collectOutputSchemas(n *dsl.NodeSpec, key string, out map[string][]byte) {
	if n.Config == nil {
		return
	}
	switch c := n.Config.(type) {
	case dsl.AgentConfig:
		if len(c.OutputSchema) > 0 {
			if b, err := dsl.CanonicalizeJSON(c.OutputSchema); err == nil {
				out[key] = b
			}
		}
	case dsl.ParallelConfig:
		if c.Task != nil {
			childKey := key + ".task"
			if c.Task.ID != "" {
				childKey = key + "." + c.Task.ID
			}
			collectOutputSchemas(c.Task, childKey, out)
		}
		for i := range c.Tasks {
			childKey := fmt.Sprintf("%s.task%d", key, i)
			if c.Tasks[i].ID != "" {
				childKey = key + "." + c.Tasks[i].ID
			}
			collectOutputSchemas(&c.Tasks[i], childKey, out)
		}
	case dsl.PipelineConfig:
		for i := range c.Stages {
			childKey := fmt.Sprintf("%s.stage%d", key, i)
			if c.Stages[i].ID != "" {
				childKey = key + "." + c.Stages[i].ID
			}
			collectOutputSchemas(&c.Stages[i], childKey, out)
		}
	}
}
