package validator

import (
	"fmt"
	"slices"

	"github.com/aethelgards/eino-workflow/pkg/dsl"
)

type edgePair struct{ from, to string }

func runTopology(wf *dsl.WorkflowDSL, me *dsl.MultiError) {
	ids := map[string]bool{
		dsl.VirtualNodeStart: true,
		dsl.VirtualNodeEnd:   true,
	}
	for i := range wf.Nodes {
		if wf.Nodes[i].ID != "" {
			ids[wf.Nodes[i].ID] = true
		}
	}

	adj := map[string][]string{}
	addEdge := func(from, to string) {
		if from == "" || to == "" {
			return
		}
		if slices.Contains(adj[from], to) {
			return
		}
		adj[from] = append(adj[from], to)
	}

	for i, e := range wf.Edges {
		p := fmt.Sprintf("$.edges[%d]", i)
		if e.From == "" || e.To == "" {
			me.Add(dsl.NewValidationError(dsl.ErrDanglingEdgeTarget, p, "edge from/to must not be empty"))
			continue
		}
		if e.To == dsl.VirtualNodeStart {
			me.Add(dsl.NewValidationError(dsl.ErrDanglingEdgeTarget, p+".to", "START cannot be an edge target"))
			continue
		}
		if e.From == dsl.VirtualNodeEnd {
			me.Add(dsl.NewValidationError(dsl.ErrDanglingEdgeTarget, p+".from", "END cannot be an edge source"))
			continue
		}
		if !ids[e.From] {
			me.Add(dsl.NewValidationError(dsl.ErrDanglingEdgeTarget, p+".from", "edge source %q does not exist", e.From))
			continue
		}
		if !ids[e.To] {
			me.Add(dsl.NewValidationError(dsl.ErrDanglingEdgeTarget, p+".to", "edge target %q does not exist", e.To))
			continue
		}
		addEdge(e.From, e.To)
	}

	// Implicit control-flow edges from branch/loop declarations.
	backEdges := map[edgePair]bool{}
	for i := range wf.Nodes {
		n := &wf.Nodes[i]
		switch c := n.Config.(type) {
		case dsl.BranchConfig:
			for _, cs := range c.Cases {
				addEdge(n.ID, cs.Target)
			}
			addEdge(n.ID, c.DefaultTarget)
		case dsl.LoopConfig:
			addEdge(n.ID, c.BodyEntry)
			addEdge(n.ID, c.ExitTarget)
			addEdge(c.BodyExit, n.ID)
			backEdges[edgePair{from: c.BodyExit, to: n.ID}] = true
		}
	}

	if len(adj[dsl.VirtualNodeStart]) == 0 {
		me.Add(dsl.NewValidationError(dsl.ErrMissingStartOrEndEdge, "$.edges",
			"no edge originates from START"))
	}
	if !hasIncoming(adj, dsl.VirtualNodeEnd) {
		me.Add(dsl.NewValidationError(dsl.ErrMissingStartOrEndEdge, "$.edges",
			"no edge terminates at END"))
	}

	forward := bfs(adj, dsl.VirtualNodeStart)
	for i := range wf.Nodes {
		if id := wf.Nodes[i].ID; id != "" && !forward[id] {
			me.Add(dsl.NewValidationError(dsl.ErrUnreachableOrDeadNode,
				fmt.Sprintf("$.nodes[%s]", id), "node %q is unreachable from START", id))
		}
	}

	reverse := reverseAdj(adj)
	backward := bfs(reverse, dsl.VirtualNodeEnd)
	for i := range wf.Nodes {
		if id := wf.Nodes[i].ID; id != "" && !backward[id] {
			me.Add(dsl.NewValidationError(dsl.ErrUnreachableOrDeadNode,
				fmt.Sprintf("$.nodes[%s]", id), "node %q cannot reach END", id))
		}
	}

	// Kahn topological sort after removing declared loop back-edges.
	if hasResidualCycle(adj, backEdges, ids) {
		me.Add(dsl.NewValidationError(dsl.ErrUndeclaredCycle, "$.edges",
			"undeclared cycle detected (wrap intentional back-edges in a loop node)"))
	}
}

func hasIncoming(adj map[string][]string, target string) bool {
	for _, tos := range adj {
		for _, to := range tos {
			if to == target {
				return true
			}
		}
	}
	return false
}

func bfs(adj map[string][]string, start string) map[string]bool {
	seen := map[string]bool{start: true}
	queue := []string{start}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, next := range adj[cur] {
			if !seen[next] {
				seen[next] = true
				queue = append(queue, next)
			}
		}
	}
	return seen
}

func reverseAdj(adj map[string][]string) map[string][]string {
	rev := make(map[string][]string, len(adj))
	for from, tos := range adj {
		for _, to := range tos {
			rev[to] = append(rev[to], from)
		}
	}
	return rev
}

func hasResidualCycle(adj map[string][]string, backEdges map[edgePair]bool, nodes map[string]bool) bool {
	indeg := make(map[string]int, len(nodes))
	for n := range nodes {
		indeg[n] = 0
	}
	for from, tos := range adj {
		for _, to := range tos {
			if backEdges[edgePair{from: from, to: to}] {
				continue
			}
			if _, ok := nodes[to]; ok {
				indeg[to]++
			}
		}
	}
	queue := make([]string, 0, len(nodes))
	for n, d := range indeg {
		if d == 0 {
			queue = append(queue, n)
		}
	}
	processed := 0
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		processed++
		for _, to := range adj[cur] {
			if backEdges[edgePair{from: cur, to: to}] {
				continue
			}
			if _, ok := indeg[to]; !ok {
				continue
			}
			indeg[to]--
			if indeg[to] == 0 {
				queue = append(queue, to)
			}
		}
	}
	return processed < len(nodes)
}
