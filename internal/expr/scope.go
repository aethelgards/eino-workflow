package expr

import (
	"github.com/google/cel-go/common/types"
)

// loopVarName is the activation/declaration name used for the loop namespace.
// CEL reserves the identifier "loop" internally, so sources referencing
// `loop.iteration` are rewritten to this safe name before compilation.
const loopVarName = "loop_ctx"

// ScopeKind identifies the static context an expression is compiled in and
// therefore which read-only namespaces are visible.
type ScopeKind uint8

const (
	ScopeGlobal        ScopeKind = iota // args, vars, nodes, budget
	ScopeParallelItem                   // + item, index
	ScopePipelineStage                  // + item, prev, index
	ScopeLoopGuard                      // + loop
	ScopeTransformOp                    // + item, index, prev
)

func (k ScopeKind) String() string {
	switch k {
	case ScopeGlobal:
		return "global"
	case ScopeParallelItem:
		return "parallel_item"
	case ScopePipelineStage:
		return "pipeline_stage"
	case ScopeLoopGuard:
		return "loop_guard"
	case ScopeTransformOp:
		return "transform_op"
	default:
		return "unknown"
	}
}

// visibleVars returns the namespaces declared for a given scope kind.
func (k ScopeKind) visibleVars() []string {
	base := []string{"args", "vars", "nodes", "budget"}
	switch k {
	case ScopeGlobal:
		return base
	case ScopeParallelItem:
		return append(base, "item", "index")
	case ScopePipelineStage:
		return append(base, "item", "prev", "index")
	case ScopeLoopGuard:
		return append(base, loopVarName)
	case ScopeTransformOp:
		return append(base, "item", "prev", "index")
	default:
		return base
	}
}

type NodeOutput struct {
	Output any `json:"output"`
}

type BudgetView struct {
	Total     *int64 `json:"total"`
	Spent     int64  `json:"spent"`
	Remaining int64  `json:"remaining"`
}

type LoopView struct {
	Iteration int64 `json:"iteration"`
}

// Scope is the immutable read-only runtime view passed to CEL evaluation.
type Scope struct {
	Args   map[string]any
	Vars   map[string]any
	Nodes  map[string]NodeOutput
	Item   any
	Prev   any
	Index  int64
	Budget BudgetView
	Loop   LoopView
}

// toActivation flattens the Scope into CEL-native map views. No Go struct
// reflection is involved; Budget.Total == nil maps to CEL null.
func (s *Scope) toActivation() map[string]any {
	if s == nil {
		s = &Scope{}
	}
	args := s.Args
	if args == nil {
		args = map[string]any{}
	}
	vars := s.Vars
	if vars == nil {
		vars = map[string]any{}
	}
	nodes := make(map[string]any, len(s.Nodes))
	for id, out := range s.Nodes {
		nodes[id] = map[string]any{"output": out.Output}
	}
	var total any = types.NullValue
	if s.Budget.Total != nil {
		total = *s.Budget.Total
	}
	budget := map[string]any{
		"total":     total,
		"spent":     s.Budget.Spent,
		"remaining": s.Budget.Remaining,
	}
	loop := map[string]any{"iteration": s.Loop.Iteration}
	return map[string]any{
		"args":      args,
		"vars":      vars,
		"nodes":     nodes,
		"budget":    budget,
		"item":      s.Item,
		"prev":      s.Prev,
		"index":     s.Index,
		loopVarName: loop,
	}
}
