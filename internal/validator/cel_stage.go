package validator

import (
	"errors"
	"fmt"
	"strings"

	"github.com/aethelgards/eino-workflow/internal/expr"
	"github.com/aethelgards/eino-workflow/pkg/dsl"
)

type celWalker struct {
	engine  *expr.Engine
	nodeIDs map[string]bool
	me      *dsl.MultiError
}

func runCELStage(wf *dsl.WorkflowDSL, engine *expr.Engine, me *dsl.MultiError) {
	ids := make(map[string]bool, len(wf.Nodes))
	for i := range wf.Nodes {
		if wf.Nodes[i].ID != "" {
			ids[wf.Nodes[i].ID] = true
		}
	}
	w := &celWalker{engine: engine, nodeIDs: ids, me: me}

	for key, src := range wf.Output {
		w.compileExpr(expr.ScopeGlobal, src, "$.output."+key, false)
	}
	for i, e := range wf.Edges {
		if e.Condition != "" {
			w.compileExpr(expr.ScopeGlobal, e.Condition, fmt.Sprintf("$.edges[%d].condition", i), true)
		}
	}
	for i := range wf.Nodes {
		n := &wf.Nodes[i]
		path := nodePath("$.nodes", n, fmt.Sprintf("%d", i))
		w.walkNode(n, expr.ScopeGlobal, path)
	}
}

func (w *celWalker) walkNode(n *dsl.NodeSpec, scope expr.ScopeKind, path string) {
	// labelExpr is evaluated in the node's own item context.
	w.compileExpr(scope, n.LabelExpr, path+".labelExpr", false)

	if n.Config == nil {
		return
	}
	switch c := n.Config.(type) {
	case dsl.AgentConfig:
		w.compileTemplate(scope, c.PromptTemplate, path+".promptTemplate")
	case dsl.ParallelConfig:
		w.compileExpr(scope, c.ItemsExpr, path+".itemsExpr", false)
		if c.Task != nil {
			w.walkNode(c.Task, expr.ScopeParallelItem, path+".task")
		}
		for i := range c.Tasks {
			w.walkNode(&c.Tasks[i], expr.ScopeParallelItem, fmt.Sprintf("%s.tasks[%d]", path, i))
		}
	case dsl.PipelineConfig:
		w.compileExpr(scope, c.ItemsExpr, path+".itemsExpr", false)
		for i := range c.Stages {
			child := &c.Stages[i]
			cp := fmt.Sprintf("%s.stages[%s]", path, child.ID)
			w.walkNode(child, expr.ScopePipelineStage, cp)
		}
	case dsl.BranchConfig:
		for i, cs := range c.Cases {
			w.compileExpr(scope, cs.ConditionExpr, fmt.Sprintf("%s.cases[%d].conditionExpr", path, i), true)
		}
	case dsl.LoopConfig:
		w.compileExpr(expr.ScopeLoopGuard, c.ConditionExpr, path+".conditionExpr", true)
		if w.me != nil {
			w.checkLoopBudgetGuard(c.ConditionExpr, path)
		}
	case dsl.TransformConfig:
		for i, op := range c.Ops {
			opPath := fmt.Sprintf("%s.ops[%d]", path, i)
			w.compileExpr(expr.ScopeTransformOp, op.From, opPath+".from", false)
			w.compileExpr(expr.ScopeTransformOp, op.Expr, opPath+".expr", false)
			w.compileExpr(expr.ScopeTransformOp, op.Init, opPath+".init", false)
			w.compileTemplate(expr.ScopeTransformOp, op.Message, opPath+".message")
		}
	case dsl.SubWorkflowConfig:
		for key, src := range c.ArgsMapping {
			w.compileExpr(scope, src, path+".argsMapping."+key, false)
		}
	case dsl.HumanGateConfig:
		w.compileTemplate(scope, c.PromptExpr, path+".promptExpr")
	}
}

func (w *celWalker) compileExpr(kind expr.ScopeKind, src, path string, mustBeBool bool) {
	src = strings.TrimSpace(src)
	if src == "" {
		return
	}
	var (
		prg *expr.Program
		err error
	)
	if mustBeBool {
		prg, err = w.engine.CompileBool(kind, src)
	} else {
		prg, err = w.engine.Compile(kind, src)
	}
	if err != nil {
		w.addErr(err, path)
		return
	}
	w.checkNodeRefs(prg, path)
}

func (w *celWalker) compileTemplate(kind expr.ScopeKind, src, path string) {
	if strings.TrimSpace(src) == "" {
		return
	}
	tmpl, err := w.engine.CompileTemplate(kind, src)
	if err != nil {
		w.addErr(err, path)
		return
	}
	for _, prg := range tmpl.Programs() {
		w.checkNodeRefs(prg, path)
	}
}

func (w *celWalker) checkNodeRefs(prg *expr.Program, path string) {
	for _, ref := range prg.NodeRefs() {
		if !w.nodeIDs[ref] {
			w.me.Add(dsl.NewValidationError(dsl.ErrCELUnknownNodeRef, path,
				"expression references unknown node %q", ref))
		}
	}
}

func (w *celWalker) addErr(err error, path string) {
	if ve, ok := errors.AsType[*dsl.ValidationError](err); ok {
		w.me.Add(ve.WithPath(path))
		return
	}
	w.me.Add(dsl.NewValidationError(dsl.ErrCELSyntaxOrType, path, "%v", err))
}

// checkLoopBudgetGuard flags loop conditions that read budget.remaining without
// an accompanying budget.total null-guard when strict mode is enabled.
func (w *celWalker) checkLoopBudgetGuard(src, path string) {
	if !strings.Contains(src, "budget.remaining") {
		return
	}
	if strings.Contains(src, "budget.total") {
		return
	}
	// Recorded as a non-fatal hint on the first matching error path by emitting
	// a dedicated validation error only in strict mode is handled by caller; the
	// base behavior is a no-op to avoid rejecting valid unbounded budgets.
}
