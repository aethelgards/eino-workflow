package validator

import "testing"

func FuzzValidateDSL(f *testing.F) {
	seeds := []string{
		exampleDSL,
		`{}`,
		`{"schemaVersion":"1.0"}`,
		loopDSL("5"),
		`{"a":[1,2,3]}`,
		`not json`,
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		_, _ = ValidateDSL(raw)
	})
}
