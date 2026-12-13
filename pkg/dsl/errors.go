package dsl

import (
	"errors"
	"fmt"
	"strings"
)

type ErrorCode string

const (
	// E10xx: size, encoding and JSON lexical guards.
	ErrEmptyPayload          ErrorCode = "E1001"
	ErrPayloadTooLarge       ErrorCode = "E1002"
	ErrInvalidUTF8OrJSON     ErrorCode = "E1003"
	ErrDuplicateJSONKey      ErrorCode = "E1004"
	ErrPrototypePollutionKey ErrorCode = "E1005"
	ErrUnknownField          ErrorCode = "E1006"
	ErrJSONDepthExceeded     ErrorCode = "E1007"

	// E11xx: topology and node semantics.
	ErrUnsupportedVersion         ErrorCode = "E1101"
	ErrInvalidNodeID              ErrorCode = "E1102"
	ErrDuplicateNodeID            ErrorCode = "E1103"
	ErrMissingStartOrEndEdge      ErrorCode = "E1104"
	ErrDanglingEdgeTarget         ErrorCode = "E1105"
	ErrUnreachableOrDeadNode      ErrorCode = "E1106"
	ErrUndeclaredCycle            ErrorCode = "E1107"
	ErrInvalidLimits              ErrorCode = "E1108"
	ErrLoopMissingMaxIterations   ErrorCode = "E1109"
	ErrStaticFanoutCapExceeded    ErrorCode = "E1110"
	ErrInvalidNodeConfig          ErrorCode = "E1111"
	ErrSubWorkflowNestingExceeded ErrorCode = "E1112"
	ErrUnsafeWorkflowRef          ErrorCode = "E1113"

	// E12xx: output JSON schema satisfiability preflight.
	ErrSchemaTopLevelNotObject   ErrorCode = "E1201"
	ErrSchemaRequiredConflict    ErrorCode = "E1202"
	ErrSchemaNumericRangeInvert  ErrorCode = "E1203"
	ErrSchemaLengthOrCardInvert  ErrorCode = "E1204"
	ErrSchemaEnumOrConstConflict ErrorCode = "E1205"
	ErrSchemaRefCycleOrInvalid   ErrorCode = "E1206"
	ErrSchemaCombinatorUnsat     ErrorCode = "E1207"
	ErrSchemaInvalidTypeOrDepth  ErrorCode = "E1208"

	// E13xx: deterministic CEL and template compilation.
	ErrCELSyntaxOrType         ErrorCode = "E1301"
	ErrCELNonDeterministicCall ErrorCode = "E1302"
	ErrTemplateUnclosedExpr    ErrorCode = "E1303"
	ErrTemplateUnmatchedClose  ErrorCode = "E1304"
	ErrTemplateEmptyExpr       ErrorCode = "E1305"
	ErrCELUnknownNodeRef       ErrorCode = "E1306"
	ErrCELConditionNotBool     ErrorCode = "E1307"
	ErrCELCostLimitExceeded    ErrorCode = "E1308"
)

type ValidationError struct {
	Code    ErrorCode `json:"code"`
	Path    string    `json:"path"`
	Message string    `json:"message"`
	Hint    string    `json:"hint,omitempty"`
}

func (e *ValidationError) Error() string {
	var b strings.Builder
	b.WriteString("[")
	b.WriteString(string(e.Code))
	b.WriteString("]")
	if e.Path != "" {
		b.WriteString(" ")
		b.WriteString(e.Path)
	}
	if e.Message != "" {
		b.WriteString(": ")
		b.WriteString(e.Message)
	}
	if e.Hint != "" {
		b.WriteString(" (hint: ")
		b.WriteString(e.Hint)
		b.WriteString(")")
	}
	return b.String()
}

// WithPath returns a copy of the error with Path set to the supplied value.
func (e *ValidationError) WithPath(path string) *ValidationError {
	cp := *e
	cp.Path = path
	return &cp
}

// PrependPath returns a copy of the error with prefix joined to the existing path.
func (e *ValidationError) PrependPath(prefix string) *ValidationError {
	cp := *e
	if cp.Path == "" {
		cp.Path = prefix
	} else {
		cp.Path = prefix + "." + cp.Path
	}
	return &cp
}

func NewValidationError(code ErrorCode, path, format string, args ...any) *ValidationError {
	return &ValidationError{
		Code:    code,
		Path:    path,
		Message: fmt.Sprintf(format, args...),
	}
}

type MultiError struct {
	Errors []*ValidationError `json:"errors"`
}

const MaxAggregatedErrors = 32

func (m *MultiError) Error() string {
	if len(m.Errors) == 0 {
		return "no validation errors"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "validation failed with %d error(s):", len(m.Errors))
	for _, e := range m.Errors {
		b.WriteString("\n  - ")
		b.WriteString(e.Error())
	}
	return b.String()
}

// Unwrap supports errors.Is / errors.AsType traversal over aggregated errors.
func (m *MultiError) Unwrap() []error {
	out := make([]error, 0, len(m.Errors))
	for _, e := range m.Errors {
		out = append(out, e)
	}
	return out
}

func (m *MultiError) add(e *ValidationError) {
	if len(m.Errors) >= MaxAggregatedErrors {
		return
	}
	m.Errors = append(m.Errors, e)
}

func (m *MultiError) Add(e *ValidationError) {
	if e != nil {
		m.add(e)
	}
}

func (m *MultiError) AddErr(err error) {
	if err == nil {
		return
	}
	if me, ok := errors.AsType[*MultiError](err); ok {
		for _, e := range me.Errors {
			m.add(e)
		}
		return
	}
	if ve, ok := errors.AsType[*ValidationError](err); ok {
		m.add(ve)
		return
	}
	m.add(&ValidationError{Code: ErrInvalidNodeConfig, Message: err.Error()})
}

func (m *MultiError) Empty() bool { return len(m.Errors) == 0 }

// AsError returns nil when empty, otherwise the MultiError itself.
func (m *MultiError) AsError() error {
	if len(m.Errors) == 0 {
		return nil
	}
	return m
}
