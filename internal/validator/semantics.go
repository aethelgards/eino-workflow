package validator

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/aethelgards/eino-workflow/pkg/dsl"
)

var (
	metaNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)
	nodeIDRe   = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]{0,63}$`)
)

var validSizeGuidelines = map[string]struct{}{
	"": {}, "small": {}, "medium": {}, "large": {}, "unrestricted": {},
}

var (
	validEfforts      = map[string]struct{}{"": {}, "low": {}, "medium": {}, "high": {}, "max": {}}
	validOnError      = map[string]struct{}{"": {}, "fail": {}, "null": {}}
	validIsolation    = map[string]struct{}{"": {}, "none": {}, "worktree": {}}
	validOnMaxIter    = map[string]struct{}{"": {}, "break_warn": {}, "fail": {}}
	validTransformOps = map[string]struct{}{
		"filter": {}, "map": {}, "flatMap": {}, "flatten": {}, "dedupeBy": {},
		"groupBy": {}, "reduce": {}, "setVar": {}, "log": {},
	}
)

func nodePath(parent string, n *dsl.NodeSpec, fallback string) string {
	id := n.ID
	if id == "" {
		id = fallback
	}
	return fmt.Sprintf("%s[%s]", parent, id)
}

// hydrateConfigs decodes every NodeSpec.RawConfig (including nested nodes)
// into its sealed typed config.
func hydrateConfigs(wf *dsl.WorkflowDSL, me *dsl.MultiError) {
	for i := range wf.Nodes {
		hydrateNode(&wf.Nodes[i], fmt.Sprintf("$.nodes"), me)
	}
}

func hydrateNode(n *dsl.NodeSpec, parentPath string, me *dsl.MultiError) {
	path := nodePath(parentPath, n, fmt.Sprintf("node%d", len(me.Errors)))
	if !n.Type.Valid() {
		me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, path, "unknown or missing node type %q", n.Type))
		return
	}
	cfg, err := dsl.DecodeNodeConfig(n.Type, n.RawConfig)
	if err != nil {
		code := dsl.ErrInvalidNodeConfig
		if strings.Contains(err.Error(), "unknown field") {
			code = dsl.ErrUnknownField
		}
		me.Add(dsl.NewValidationError(code, path+".config", "%v", err))
		return
	}
	n.Config = cfg
	switch c := cfg.(type) {
	case dsl.ParallelConfig:
		if c.Task != nil {
			hydrateNode(c.Task, path+".task", me)
		}
		for i := range c.Tasks {
			hydrateNode(&c.Tasks[i], fmt.Sprintf("%s.tasks", path), me)
		}
	case dsl.PipelineConfig:
		for i := range c.Stages {
			hydrateNode(&c.Stages[i], path+".stages", me)
		}
	}
}

func runSemantics(wf *dsl.WorkflowDSL, cfg *validateConfig, me *dsl.MultiError) {
	if wf.SchemaVersion != dsl.SchemaVersionV1 {
		me.Add(dsl.NewValidationError(dsl.ErrUnsupportedVersion, "$.schemaVersion",
			"unsupported schemaVersion %q (want %q)", wf.SchemaVersion, dsl.SchemaVersionV1))
	}

	if wf.Meta.Name == "" {
		me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, "$.meta.name", "meta.name is required"))
	} else if !metaNameRe.MatchString(wf.Meta.Name) {
		me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, "$.meta.name",
			"meta.name %q must match %s", wf.Meta.Name, metaNameRe.String()))
	}
	if _, ok := validSizeGuidelines[wf.Meta.SizeGuideline]; !ok {
		me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, "$.meta.sizeGuideline",
			"invalid sizeGuideline %q", wf.Meta.SizeGuideline))
	}

	declaredPhases := make(map[string]bool, len(wf.Meta.Phases))
	for i, ph := range wf.Meta.Phases {
		p := fmt.Sprintf("$.meta.phases[%d].title", i)
		if strings.TrimSpace(ph.Title) == "" {
			me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, p, "phase title must not be empty"))
			continue
		}
		if declaredPhases[ph.Title] {
			me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, p, "duplicate phase title %q", ph.Title))
		}
		declaredPhases[ph.Title] = true
	}

	validateLimits(wf.Limits, me)

	if len(wf.Nodes) == 0 {
		me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, "$.nodes", "at least one node is required"))
	}
	if len(wf.Nodes) > dsl.MaxTopNodes {
		me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, "$.nodes",
			"too many top-level nodes: %d (max %d)", len(wf.Nodes), dsl.MaxTopNodes))
	}
	if len(wf.Output) == 0 {
		me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, "$.output", "output mapping must not be empty"))
	}

	topIDs := make(map[string]bool, len(wf.Nodes))
	for i := range wf.Nodes {
		n := &wf.Nodes[i]
		path := nodePath("$.nodes", n, fmt.Sprintf("%d", i))
		if n.ID == "" {
			me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeID, path+".id", "node id is required"))
		} else if n.ID == dsl.VirtualNodeStart || n.ID == dsl.VirtualNodeEnd {
			me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeID, path+".id",
				"node id %q is reserved", n.ID))
		} else if !nodeIDRe.MatchString(n.ID) {
			me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeID, path+".id",
				"node id %q must match %s", n.ID, nodeIDRe.String()))
		} else if topIDs[n.ID] {
			me.Add(dsl.NewValidationError(dsl.ErrDuplicateNodeID, path+".id",
				"duplicate node id %q", n.ID))
		} else {
			topIDs[n.ID] = true
		}
	}

	for i := range wf.Nodes {
		n := &wf.Nodes[i]
		path := nodePath("$.nodes", n, fmt.Sprintf("%d", i))
		validateNodeSemantics(n, path, wf, cfg, declaredPhases, topIDs, me)
	}
}

func validateLimits(l *dsl.LimitsSpec, me *dsl.MultiError) {
	if l == nil {
		return
	}
	if l.MaxConcurrentAgents != nil {
		v := *l.MaxConcurrentAgents
		if v < 1 || v > 256 {
			me.Add(dsl.NewValidationError(dsl.ErrInvalidLimits, "$.limits.maxConcurrentAgents",
				"maxConcurrentAgents must be in [1,256], got %d", v))
		}
	}
	if l.MaxTotalAgents != nil {
		v := *l.MaxTotalAgents
		if v < 1 || v > 1000 {
			me.Add(dsl.NewValidationError(dsl.ErrInvalidLimits, "$.limits.maxTotalAgents",
				"maxTotalAgents must be in [1,1000], got %d", v))
		}
	}
	if l.DefaultStallMs != nil {
		v := *l.DefaultStallMs
		if v < 1000 || v > 3_600_000 {
			me.Add(dsl.NewValidationError(dsl.ErrInvalidLimits, "$.limits.defaultStallMs",
				"defaultStallMs must be in [1000,3600000], got %d", v))
		}
	}
	if l.PrefixStaggerMs != nil {
		v := *l.PrefixStaggerMs
		if v < 0 || v > 60_000 {
			me.Add(dsl.NewValidationError(dsl.ErrInvalidLimits, "$.limits.prefixStaggerMs",
				"prefixStaggerMs must be in [0,60000], got %d", v))
		}
	}
}

func validateNodeSemantics(
	n *dsl.NodeSpec,
	path string,
	wf *dsl.WorkflowDSL,
	cfg *validateConfig,
	declaredPhases map[string]bool,
	topIDs map[string]bool,
	me *dsl.MultiError,
) {
	if n.Phase != "" && !declaredPhases[n.Phase] {
		me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, path+".phase",
			"phase %q is not declared in meta.phases", n.Phase))
	}
	if n.Config == nil {
		return
	}
	switch c := n.Config.(type) {
	case dsl.AgentConfig:
		validateAgent(c, path, me)
	case dsl.ParallelConfig:
		validateParallel(c, path, wf, cfg, declaredPhases, topIDs, me)
	case dsl.PipelineConfig:
		validatePipeline(c, path, wf, cfg, declaredPhases, topIDs, me)
	case dsl.BranchConfig:
		validateBranch(c, path, topIDs, me)
	case dsl.LoopConfig:
		validateLoop(c, path, topIDs, me)
	case dsl.TransformConfig:
		validateTransform(c, path, me)
	case dsl.SubWorkflowConfig:
		validateSubWorkflow(c, path, cfg, me)
	case dsl.HumanGateConfig:
		validateHumanGate(c, path, me)
	}
}

func validateAgent(c dsl.AgentConfig, path string, me *dsl.MultiError) {
	if strings.TrimSpace(c.PromptTemplate) == "" {
		me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, path+".promptTemplate", "promptTemplate is required"))
	}
	if _, ok := validEfforts[c.Effort]; !ok {
		me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, path+".effort", "invalid effort %q", c.Effort))
	}
	if _, ok := validOnError[c.OnError]; !ok {
		me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, path+".onError", "invalid onError %q", c.OnError))
	}
	if _, ok := validIsolation[c.Isolation]; !ok {
		me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, path+".isolation", "invalid isolation %q", c.Isolation))
	}
	if c.MaxStructuredOutputRetry != nil {
		v := *c.MaxStructuredOutputRetry
		if v < 1 || v > 10 {
			me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, path+".maxStructuredOutputRetries",
				"maxStructuredOutputRetries must be in [1,10], got %d", v))
		}
	}
	if c.StallMs != nil && *c.StallMs <= 0 {
		me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, path+".stallMs", "stallMs must be > 0"))
	}
}

func validateParallel(c dsl.ParallelConfig, path string, wf *dsl.WorkflowDSL, cfg *validateConfig, phases map[string]bool, topIDs map[string]bool, me *dsl.MultiError) {
	switch c.Mode {
	case "static":
		if len(c.Tasks) == 0 {
			me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, path+".tasks", "static parallel requires non-empty tasks"))
		}
		if len(c.Tasks) > dsl.MaxFanoutItems {
			me.Add(dsl.NewValidationError(dsl.ErrStaticFanoutCapExceeded, path+".tasks",
				"static fanout %d exceeds cap %d", len(c.Tasks), dsl.MaxFanoutItems))
		}
		if c.Task != nil || c.ItemsExpr != "" {
			me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, path,
				"static parallel must not set task/itemsExpr"))
		}
		seen := map[string]bool{}
		for i := range c.Tasks {
			child := &c.Tasks[i]
			cp := fmt.Sprintf("%s.tasks[%d]", path, i)
			validateNested(child, cp, wf, cfg, phases, topIDs, me, false)
			if child.ID != "" {
				if seen[child.ID] {
					me.Add(dsl.NewValidationError(dsl.ErrDuplicateNodeID, cp+".id", "duplicate task id %q", child.ID))
				}
				seen[child.ID] = true
			}
		}
	case "dynamic":
		if c.ItemsExpr == "" {
			me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, path+".itemsExpr", "dynamic parallel requires itemsExpr"))
		}
		if c.Task == nil {
			me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, path+".task", "dynamic parallel requires task"))
		}
		if len(c.Tasks) > 0 {
			me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, path+".tasks", "dynamic parallel must not set tasks"))
		}
		if c.Task != nil {
			validateNested(c.Task, path+".task", wf, cfg, phases, topIDs, me, false)
		}
	default:
		me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, path+".mode", "invalid parallel mode %q", c.Mode))
	}
}

func validatePipeline(c dsl.PipelineConfig, path string, wf *dsl.WorkflowDSL, cfg *validateConfig, phases map[string]bool, topIDs map[string]bool, me *dsl.MultiError) {
	if c.ItemsExpr == "" {
		me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, path+".itemsExpr", "pipeline requires itemsExpr"))
	}
	if len(c.Stages) == 0 {
		me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, path+".stages", "pipeline requires at least one stage"))
	}
	if len(c.Stages) > 32 {
		me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, path+".stages",
			"pipeline stages %d exceeds cap 32", len(c.Stages)))
	}
	seen := map[string]bool{}
	for i := range c.Stages {
		child := &c.Stages[i]
		cp := fmt.Sprintf("%s.stages[%d]", path, i)
		switch child.Type {
		case dsl.NodeTypeAgent, dsl.NodeTypeTransform, dsl.NodeTypeParallel:
		default:
			me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, cp+".type",
				"pipeline stage type %q not allowed (agent|transform|parallel)", child.Type))
		}
		if child.ID == "" {
			me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeID, cp+".id", "pipeline stage id is required"))
		} else if seen[child.ID] {
			me.Add(dsl.NewValidationError(dsl.ErrDuplicateNodeID, cp+".id", "duplicate stage id %q", child.ID))
		}
		seen[child.ID] = true
		validateNested(child, cp, wf, cfg, phases, topIDs, me, true)
	}
}

// validateNested validates a nested NodeSpec (pipeline stage / parallel task).
func validateNested(n *dsl.NodeSpec, path string, wf *dsl.WorkflowDSL, cfg *validateConfig, phases map[string]bool, topIDs map[string]bool, me *dsl.MultiError, pipelineStage bool) {
	if pipelineStage {
		// pipeline stage subnodes already type-checked by caller
	} else {
		switch n.Type {
		case dsl.NodeTypeLoop, dsl.NodeTypeBranch, dsl.NodeTypeHumanGate:
			me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, path+".type",
				"node type %q is not allowed inside parallel", n.Type))
		}
	}
	if n.ID != "" && !nodeIDRe.MatchString(n.ID) {
		me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeID, path+".id", "invalid nested node id %q", n.ID))
	}
	if n.Phase != "" && !phases[n.Phase] {
		me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, path+".phase",
			"phase %q is not declared in meta.phases", n.Phase))
	}
	validateNodeSemantics(n, path, wf, cfg, phases, topIDs, me)
}

func validateBranch(c dsl.BranchConfig, path string, topIDs map[string]bool, me *dsl.MultiError) {
	if len(c.Cases) == 0 {
		me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, path+".cases", "branch requires at least one case"))
	}
	for i, cs := range c.Cases {
		cp := fmt.Sprintf("%s.cases[%d]", path, i)
		if strings.TrimSpace(cs.ConditionExpr) == "" {
			me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, cp+".conditionExpr", "conditionExpr is required"))
		}
		validateTargetRef(cs.Target, cp+".target", topIDs, me, true)
	}
	validateTargetRef(c.DefaultTarget, path+".defaultTarget", topIDs, me, true)
}

func validateLoop(c dsl.LoopConfig, path string, topIDs map[string]bool, me *dsl.MultiError) {
	if strings.TrimSpace(c.ConditionExpr) == "" {
		me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, path+".conditionExpr", "conditionExpr is required"))
	}
	if c.MaxIterations < 1 || c.MaxIterations > 1000 {
		me.Add(dsl.NewValidationError(dsl.ErrLoopMissingMaxIterations, path+".maxIterations",
			"maxIterations must be in [1,1000], got %d", c.MaxIterations))
	}
	if _, ok := validOnMaxIter[c.OnMaxIter]; !ok {
		me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, path+".onMaxIterations", "invalid onMaxIterations %q", c.OnMaxIter))
	}
	validateTargetRef(c.BodyEntry, path+".bodyEntry", topIDs, me, false)
	validateTargetRef(c.BodyExit, path+".bodyExit", topIDs, me, false)
	validateTargetRef(c.ExitTarget, path+".exitTarget", topIDs, me, true)
}

func validateTransform(c dsl.TransformConfig, path string, me *dsl.MultiError) {
	if len(c.Ops) == 0 {
		me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, path+".ops", "transform requires at least one op"))
	}
	for i, op := range c.Ops {
		opPath := fmt.Sprintf("%s.ops[%d]", path, i)
		if _, ok := validTransformOps[op.Op]; !ok {
			me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, opPath+".op", "unknown transform op %q", op.Op))
			continue
		}
		need := func(field, val string) {
			if strings.TrimSpace(val) == "" {
				me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, opPath+"."+field,
					"op %q requires %s", op.Op, field))
			}
		}
		switch op.Op {
		case "filter", "map", "flatMap", "dedupeBy", "groupBy":
			need("from", op.From)
			need("expr", op.Expr)
		case "flatten":
			need("from", op.From)
		case "reduce":
			need("from", op.From)
			need("expr", op.Expr)
			need("init", op.Init)
		case "setVar":
			need("expr", op.Expr)
			need("as", op.As)
		case "log":
			need("message", op.Message)
		}
	}
}

func validateSubWorkflow(c dsl.SubWorkflowConfig, path string, cfg *validateConfig, me *dsl.MultiError) {
	if strings.TrimSpace(c.WorkflowRef) == "" {
		me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, path+".workflowRef", "workflowRef is required"))
	} else if unsafeWorkflowRef(c.WorkflowRef) {
		me.Add(dsl.NewValidationError(dsl.ErrUnsafeWorkflowRef, path+".workflowRef",
			"unsafe workflowRef %q (path traversal/absolute/control characters)", c.WorkflowRef))
	}
	if cfg.nestingDepth >= dsl.MaxNestingDepth {
		me.Add(dsl.NewValidationError(dsl.ErrSubWorkflowNestingExceeded, path+".workflowRef",
			"sub_workflow nesting exceeds max depth %d", dsl.MaxNestingDepth))
	}
}

func validateHumanGate(c dsl.HumanGateConfig, path string, me *dsl.MultiError) {
	if strings.TrimSpace(c.PromptExpr) == "" {
		me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, path+".promptExpr", "promptExpr is required"))
	}
	if c.TimeoutMs != nil && *c.TimeoutMs <= 0 {
		me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, path+".timeoutMs", "timeoutMs must be > 0"))
	}
}

func validateTargetRef(target, path string, topIDs map[string]bool, me *dsl.MultiError, allowEnd bool) {
	if target == "" {
		me.Add(dsl.NewValidationError(dsl.ErrInvalidNodeConfig, path, "target is required"))
		return
	}
	if target == dsl.VirtualNodeEnd {
		if allowEnd {
			return
		}
		me.Add(dsl.NewValidationError(dsl.ErrDanglingEdgeTarget, path, "END is not allowed here"))
		return
	}
	if target == dsl.VirtualNodeStart {
		me.Add(dsl.NewValidationError(dsl.ErrDanglingEdgeTarget, path, "START is not a valid target"))
		return
	}
	if !topIDs[target] {
		me.Add(dsl.NewValidationError(dsl.ErrDanglingEdgeTarget, path, "target node %q does not exist", target))
	}
}

func unsafeWorkflowRef(ref string) bool {
	if strings.Contains(ref, "..") || strings.HasPrefix(ref, "/") ||
		strings.Contains(ref, "\\") || strings.HasPrefix(ref, "~") {
		return true
	}
	for _, r := range ref {
		if r == 0 || r < 0x20 {
			return true
		}
	}
	return false
}
