package dsl

// 8 concrete node configuration types. Each implements the sealed NodeConfig
// interface via an unexported marker method.

type AgentConfig struct {
	PromptTemplate           string         `json:"promptTemplate"`
	RunnerType               string         `json:"runnerType,omitempty"`
	Model                    string         `json:"model,omitempty"`
	Effort                   string         `json:"effort,omitempty"`
	OutputSchema             map[string]any `json:"outputSchema,omitempty"`
	StallMs                  *int64         `json:"stallMs,omitempty"`
	Isolation                string         `json:"isolation,omitempty"`
	OnError                  string         `json:"onError,omitempty"`
	MaxStructuredOutputRetry *int           `json:"maxStructuredOutputRetries,omitempty"`
}

func (AgentConfig) NodeType() NodeType { return NodeTypeAgent }
func (AgentConfig) nodeConfigMarker()  {}

type ParallelConfig struct {
	Mode       string     `json:"mode"`
	ItemsExpr  string     `json:"itemsExpr,omitempty"`
	Task       *NodeSpec  `json:"task,omitempty"`
	Tasks      []NodeSpec `json:"tasks,omitempty"`
	FilterNull bool       `json:"filterNull,omitempty"`
}

func (ParallelConfig) NodeType() NodeType { return NodeTypeParallel }
func (ParallelConfig) nodeConfigMarker()  {}

type PipelineConfig struct {
	ItemsExpr        string     `json:"itemsExpr"`
	Stages           []NodeSpec `json:"stages"`
	PassOriginalItem bool       `json:"passOriginalItem,omitempty"`
}

func (PipelineConfig) NodeType() NodeType { return NodeTypePipeline }
func (PipelineConfig) nodeConfigMarker()  {}

type BranchConfig struct {
	Cases         []BranchCaseSpec `json:"cases"`
	DefaultTarget string           `json:"defaultTarget"`
}

func (BranchConfig) NodeType() NodeType { return NodeTypeBranch }
func (BranchConfig) nodeConfigMarker()  {}

type BranchCaseSpec struct {
	ConditionExpr string `json:"conditionExpr"`
	Target        string `json:"target"`
}

type LoopConfig struct {
	ConditionExpr string `json:"conditionExpr"`
	BodyEntry     string `json:"bodyEntry"`
	BodyExit      string `json:"bodyExit"`
	ExitTarget    string `json:"exitTarget"`
	MaxIterations int    `json:"maxIterations"`
	OnMaxIter     string `json:"onMaxIterations,omitempty"`
}

func (LoopConfig) NodeType() NodeType { return NodeTypeLoop }
func (LoopConfig) nodeConfigMarker()  {}

type TransformConfig struct {
	Ops []TransformOpSpec `json:"ops"`
}

func (TransformConfig) NodeType() NodeType { return NodeTypeTransform }
func (TransformConfig) nodeConfigMarker()  {}

type TransformOpSpec struct {
	Op      string `json:"op"`
	From    string `json:"from,omitempty"`
	Expr    string `json:"expr,omitempty"`
	Init    string `json:"init,omitempty"`
	Message string `json:"message,omitempty"`
	As      string `json:"as,omitempty"`
}

type SubWorkflowConfig struct {
	WorkflowRef string            `json:"workflowRef"`
	ArgsMapping map[string]string `json:"argsMapping,omitempty"`
}

func (SubWorkflowConfig) NodeType() NodeType { return NodeTypeSubWorkflow }
func (SubWorkflowConfig) nodeConfigMarker()  {}

type HumanGateConfig struct {
	PromptExpr     string         `json:"promptExpr"`
	ApprovalSchema map[string]any `json:"approvalSchema,omitempty"`
	TimeoutMs      *int64         `json:"timeoutMs,omitempty"`
}

func (HumanGateConfig) NodeType() NodeType { return NodeTypeHumanGate }
func (HumanGateConfig) nodeConfigMarker()  {}
