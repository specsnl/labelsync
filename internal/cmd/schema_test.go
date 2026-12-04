package cmd_test

import (
	"encoding/json"
	"testing"

	"github.com/specsnl/labelsync/internal/config"
)

// The schema is a file, so it goes to stdout byte for byte whatever --output
// says: wrapping a JSON document in a JSON record would break
// `labelsync schema > labels.schema.json`.
func TestSchema(t *testing.T) {
	for _, args := range [][]string{
		{"schema"},
		{"schema", "--output=json"},
	} {
		t.Run(args[len(args)-1], func(t *testing.T) {
			_, stdout, stderr, err := run(t, nil, args...)
			if err != nil {
				t.Fatalf("schema: %v", err)
			}

			if stdout != string(config.Schema()) {
				t.Errorf("stdout is not the embedded schema:\n%s", stdout)
			}

			if !json.Valid([]byte(stdout)) {
				t.Error("stdout is not valid JSON")
			}

			if stderr != "" {
				t.Errorf("schema narrated on stderr: %q", stderr)
			}
		})
	}
}
