package dsl

import "encoding/json"

const (
	SchemaVersionV1  = "1.0"
	VirtualNodeStart = "START"
	VirtualNodeEnd   = "END"
)

// Resource ceilings enforced during static validation.
const (
	MaxDSLBytes     = 512 * 1024
	MaxJSONDepth    = 64
	MaxTopNodes     = 512
	MaxFanoutItems  = 4096
	MaxNestingDepth = 1
)

type WorkflowDSL struct {
	SchemaVersion string            `json:"schemaVersion"`
	Meta          Meta              `json:"meta"`
	Inputs        map[string]any    `json:"inputs,omitempty"`
	Vars          map[string]any    `json:"vars,omitempty"`
	Limits        *LimitsSpec       `json:"limits,omitempty"`
	Nodes         []NodeSpec        `json:"nodes"`
	Edges         []EdgeSpec        `json:"edges"`
	Output        map[string]string `json:"output"`

	// Filled by validation stage 5. Read-only derived artifacts, never serialized.
	CanonicalHash           string            `json:"-"`
	NormalizedOutputSchemas map[string][]byte `json:"-"`
	NodeIndex               map[string]int    `json:"-"`
}

type Meta struct {
	Name          string      `json:"name"`
	Description   string      `json:"description,omitempty"`
	WhenToUse     string      `json:"whenToUse,omitempty"`
	Phases        []PhaseSpec `json:"phases,omitempty"`
	SizeGuideline string      `json:"sizeGuideline,omitempty"`
}

type PhaseSpec struct {
	Title  string `json:"title"`
	Detail string `json:"detail,omitempty"`
}

type LimitsSpec struct {
	MaxConcurrentAgents *int   `json:"maxConcurrentAgents,omitempty"`
	MaxTotalAgents      *int   `json:"maxTotalAgents,omitempty"`
	DefaultStallMs      *int64 `json:"defaultStallMs,omitempty"`
	PrefixStaggerMs     *int64 `json:"prefixStaggerMs,omitempty"`
}

type EdgeSpec struct {
	From      string `json:"from"`
	To        string `json:"to"`
	Condition string `json:"condition,omitempty"`
}

// RawConfigAlias is exported for downstream packages that need to inspect the
// original polymorphic configuration bytes without importing validator logic.
type RawConfigAlias = json.RawMessage
