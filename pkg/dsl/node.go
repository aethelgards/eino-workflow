package dsl

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
)

type NodeType string

const (
	NodeTypeAgent       NodeType = "agent"
	NodeTypeParallel    NodeType = "parallel"
	NodeTypePipeline    NodeType = "pipeline"
	NodeTypeBranch      NodeType = "branch"
	NodeTypeLoop        NodeType = "loop"
	NodeTypeTransform   NodeType = "transform"
	NodeTypeSubWorkflow NodeType = "sub_workflow"
	NodeTypeHumanGate   NodeType = "human_gate"
)

var validNodeTypes = map[NodeType]struct{}{
	NodeTypeAgent:       {},
	NodeTypeParallel:    {},
	NodeTypePipeline:    {},
	NodeTypeBranch:      {},
	NodeTypeLoop:        {},
	NodeTypeTransform:   {},
	NodeTypeSubWorkflow: {},
	NodeTypeHumanGate:   {},
}

func (t NodeType) Valid() bool {
	_, ok := validNodeTypes[t]
	return ok
}

// NodeConfig is a sealed interface: external packages cannot implement it.
type NodeConfig interface {
	NodeType() NodeType
	nodeConfigMarker()
}

type NodeSpec struct {
	ID        string          `json:"id"`
	Type      NodeType        `json:"type"`
	Phase     string          `json:"phase,omitempty"`
	Label     string          `json:"label,omitempty"`
	LabelExpr string          `json:"labelExpr,omitempty"`
	AssignTo  string          `json:"assignTo,omitempty"`
	RawConfig json.RawMessage `json:"config"`

	// Typed configuration hydrated after strict decoding. Not serialized.
	Config NodeConfig `json:"-"`
}

// envelopeKeys are NodeSpec fields that are not part of the polymorphic config.
var envelopeKeys = map[string]struct{}{
	"id": {}, "type": {}, "phase": {}, "label": {}, "labelExpr": {},
	"assignTo": {}, "config": {},
}

// UnmarshalJSON implements the "config wrapper is optional" shorthand described
// in the spec: unknown envelope keys are treated as flattened config fields.
// Typed config decoding later rejects genuinely unknown fields.
func (n *NodeSpec) UnmarshalJSON(data []byte) error {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return err
	}
	cfg := make(map[string]json.RawMessage)
	for k, v := range top {
		switch k {
		case "id":
			if err := json.Unmarshal(v, &n.ID); err != nil {
				return err
			}
		case "type":
			var s string
			if err := json.Unmarshal(v, &s); err != nil {
				return err
			}
			n.Type = NodeType(s)
		case "phase":
			if err := json.Unmarshal(v, &n.Phase); err != nil {
				return err
			}
		case "label":
			if err := json.Unmarshal(v, &n.Label); err != nil {
				return err
			}
		case "labelExpr":
			if err := json.Unmarshal(v, &n.LabelExpr); err != nil {
				return err
			}
		case "assignTo":
			if err := json.Unmarshal(v, &n.AssignTo); err != nil {
				return err
			}
		case "config":
			var cm map[string]json.RawMessage
			if err := json.Unmarshal(v, &cm); err != nil {
				return fmt.Errorf("config must be an object: %w", err)
			}
			maps.Copy(cfg, cm)
		default:
			cfg[k] = v
		}
	}
	if len(cfg) > 0 {
		buf, err := json.Marshal(cfg)
		if err != nil {
			return err
		}
		n.RawConfig = buf
	}
	return nil
}

// MarshalJSON emits the canonical envelope + config wrapper representation.
func (n NodeSpec) MarshalJSON() ([]byte, error) {
	m := map[string]any{
		"id":   n.ID,
		"type": string(n.Type),
	}
	if n.Phase != "" {
		m["phase"] = n.Phase
	}
	if n.Label != "" {
		m["label"] = n.Label
	}
	if n.LabelExpr != "" {
		m["labelExpr"] = n.LabelExpr
	}
	if n.AssignTo != "" {
		m["assignTo"] = n.AssignTo
	}
	if len(n.RawConfig) > 0 {
		m["config"] = json.RawMessage(n.RawConfig)
	}
	return json.Marshal(m)
}

// DecodeNodeConfig strictly decodes the raw config bytes into the concrete,
// sealed NodeConfig implementation for the supplied node type.
func DecodeNodeConfig(t NodeType, raw json.RawMessage) (NodeConfig, error) {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		raw = []byte("{}")
	}
	decode := func(dst any) error {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(dst); err != nil {
			return err
		}
		if _, err := dec.Token(); err != io.EOF {
			return fmt.Errorf("trailing token in node config")
		}
		return nil
	}
	switch t {
	case NodeTypeAgent:
		var c AgentConfig
		if err := decode(&c); err != nil {
			return nil, err
		}
		return c, nil
	case NodeTypeParallel:
		var c ParallelConfig
		if err := decode(&c); err != nil {
			return nil, err
		}
		return c, nil
	case NodeTypePipeline:
		var c PipelineConfig
		if err := decode(&c); err != nil {
			return nil, err
		}
		return c, nil
	case NodeTypeBranch:
		var c BranchConfig
		if err := decode(&c); err != nil {
			return nil, err
		}
		return c, nil
	case NodeTypeLoop:
		var c LoopConfig
		if err := decode(&c); err != nil {
			return nil, err
		}
		return c, nil
	case NodeTypeTransform:
		var c TransformConfig
		if err := decode(&c); err != nil {
			return nil, err
		}
		return c, nil
	case NodeTypeSubWorkflow:
		var c SubWorkflowConfig
		if err := decode(&c); err != nil {
			return nil, err
		}
		return c, nil
	case NodeTypeHumanGate:
		var c HumanGateConfig
		if err := decode(&c); err != nil {
			return nil, err
		}
		return c, nil
	default:
		return nil, fmt.Errorf("unknown node type %q", t)
	}
}
