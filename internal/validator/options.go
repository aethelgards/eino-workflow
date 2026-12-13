package validator

import "github.com/aethelgards/eino-workflow/pkg/dsl"

// SubWorkflowResolver resolves a workflowRef into raw DSL bytes for
// cross-file (compile-time) validation.
type SubWorkflowResolver func(ref string) ([]byte, error)

type validateConfig struct {
	maxBytes     int
	maxDepth     int
	nestingDepth int
	strict       bool
	resolver     SubWorkflowResolver
}

func defaultConfig() *validateConfig {
	return &validateConfig{
		maxBytes: dsl.MaxDSLBytes,
		maxDepth: dsl.MaxJSONDepth,
	}
}

type ValidateOption func(*validateConfig)

func WithMaxBytes(n int) ValidateOption {
	return func(c *validateConfig) {
		if n > 0 {
			c.maxBytes = n
		}
	}
}

func WithMaxDepth(n int) ValidateOption {
	return func(c *validateConfig) {
		if n > 0 {
			c.maxDepth = n
		}
	}
}

// WithNestingDepth seeds the sub_workflow nesting depth (top-level DSL is 0).
func WithNestingDepth(depth int) ValidateOption {
	return func(c *validateConfig) {
		if depth >= 0 {
			c.nestingDepth = depth
		}
	}
}

func WithStrictMode(strict bool) ValidateOption {
	return func(c *validateConfig) {
		c.strict = strict
	}
}

func WithSubWorkflowResolver(r SubWorkflowResolver) ValidateOption {
	return func(c *validateConfig) {
		c.resolver = r
	}
}
