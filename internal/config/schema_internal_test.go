package config

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/specsnl/labelsync/internal/labelsync"
)

func loadSchema(t *testing.T) map[string]any {
	t.Helper()

	var doc map[string]any
	if err := json.Unmarshal(Schema(), &doc); err != nil {
		t.Fatalf("the schema is not valid JSON: %v", err)
	}

	return doc
}

// schemaAt follows a path of object keys through the schema, failing the test
// when one is missing.
func schemaAt(t *testing.T, doc map[string]any, path ...string) map[string]any {
	t.Helper()

	node := doc

	for _, key := range path {
		next, ok := node[key].(map[string]any)
		if !ok {
			t.Fatalf("schema has no object at %s", strings.Join(path, "."))
		}

		node = next
	}

	return node
}

func TestSchema_Header(t *testing.T) {
	doc := loadSchema(t)

	if got := doc["$schema"]; got != "https://json-schema.org/draft/2020-12/schema" {
		t.Errorf("$schema = %v, want draft 2020-12", got)
	}

	if got := doc["$id"]; got != labelsync.SchemaURL {
		t.Errorf("$id = %v, want %s", got, labelsync.SchemaURL)
	}

	version := schemaAt(t, doc, "properties", "version")
	if got := version["const"]; got != float64(SchemaVersion) {
		t.Errorf("version const = %v, want %d", got, SchemaVersion)
	}
}

// TestSchema_MatchesStructs is the drift test: every key a config struct
// accepts is a property in the schema, and every property is a key. A field
// added to a struct fails here until the schema describes it, and so does a
// property for a key the loader would reject as unknown.
func TestSchema_MatchesStructs(t *testing.T) {
	doc := loadSchema(t)

	tests := []struct {
		name string
		typ  reflect.Type
		path []string
	}{
		{"config", reflect.TypeFor[Config](), nil},
		{"defaults", reflect.TypeFor[Defaults](), []string{"properties", "defaults"}},
		{"group", reflect.TypeFor[Group](), []string{"$defs", "group"}},
		{"label", reflect.TypeFor[Label](), []string{"properties", "labels", "items"}},
		{"rename", reflect.TypeFor[Rename](), []string{"properties", "renames", "items"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			object := schemaAt(t, doc, tc.path...)

			if object["additionalProperties"] != false {
				t.Errorf("additionalProperties = %v, want false — the loader rejects unknown keys", object["additionalProperties"])
			}

			properties := schemaAt(t, object, "properties")

			var want, got []string

			for key := range yamlFields(tc.typ) {
				want = append(want, key)
			}

			for key, property := range properties {
				got = append(got, key)

				description, _ := property.(map[string]any)["description"].(string)
				if description == "" {
					t.Errorf("property %q has no description — it is what an editor shows on hover", key)
				}
			}

			slices.Sort(want)
			slices.Sort(got)

			if !slices.Equal(got, want) {
				t.Errorf("schema properties = %v, struct keys = %v", got, want)
			}
		})
	}
}

// TestSchema_ReposTakesNoFilters holds the schema's "a repos group sets no
// filter" rule to the one the loader enforces, so an editor marks exactly the
// keys a run would reject.
func TestSchema_ReposTakesNoFilters(t *testing.T) {
	doc := loadSchema(t)
	forbidden := schemaAt(t, doc, "$defs", "group", "then", "properties")

	var got []string

	for key, value := range forbidden {
		if value != false {
			t.Errorf("then.properties.%s = %v, want false", key, value)
		}

		got = append(got, key)
	}

	want := slices.Clone(filterKeys)

	slices.Sort(got)
	slices.Sort(want)

	if !slices.Equal(got, want) {
		t.Errorf("keys a repos group may not set: schema %v, loader %v", got, want)
	}
}

func TestSchema_ModelineIsFirst(t *testing.T) {
	exported, err := Export("specsnl/labelsync", []Label{{Name: "bug", Color: "d73a4a"}})
	if err != nil {
		t.Fatalf("Export() error = %v", err)
	}

	for name, file := range map[string][]byte{"scaffold": Scaffold(), "export": exported} {
		first, _, _ := bytes.Cut(file, []byte("\n"))

		if string(first) != SchemaModeline {
			t.Errorf("%s starts with %q, want %q", name, first, SchemaModeline)
		}
	}
}
