package config

import (
	_ "embed"
	"slices"

	"github.com/specsnl/labelsync/internal/labelsync"
)

// SchemaModeline is the first line init and export write. yaml-language-server
// reads it to find the schema, which is what gives an editor completion, hover
// documentation, and a mark on a misspelt key before anything is run.
//
// It is a comment rather than a $schema key because a key labelsync does not
// know is an error, and a modeline is what the YAML tooling expects anyway.
const SchemaModeline = "# yaml-language-server: $schema=" + labelsync.SchemaURL

// schema is the JSON Schema for config version 1. It is an editor aid, not a
// validator: validate.go stays the authority, and the schema only carries the
// rules a schema can express. The docs site mounts the same file, so the copy
// `labelsync schema` prints and the one at SchemaURL are one file.
//
//go:embed schema/v1.json
var schema []byte

// Schema returns the config's JSON Schema.
func Schema() []byte {
	return slices.Clone(schema)
}
