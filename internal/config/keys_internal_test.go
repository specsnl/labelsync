package config

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/specsnl/labelsync/internal/labelsync"
)

func TestParse_UnknownKeys(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		want string
	}{
		{
			name: "top level",
			yaml: "version: 1\nlables: []\n",
			want: `unknown config key: line 2: "lables" at the top level — did you mean "labels"?`,
		},
		{
			name: "top level, nothing close",
			yaml: "version: 1\ncolour_scheme: dark\n",
			want: `unknown config key: line 2: "colour_scheme" at the top level`,
		},
		{
			name: "defaults",
			yaml: "version: 1\ndefaults:\n  group: [all]\n",
			want: `unknown config key: line 3: "group" in defaults — did you mean "groups"?`,
		},
		{
			name: "group",
			yaml: "version: 1\ngroups:\n  php-images:\n    org: specsnl\n    topic: docker\n",
			want: `unknown config key: line 5: "topic" in group "php-images" — did you mean "topics"?`,
		},
		{
			name: "group, misspelt filter",
			yaml: "version: 1\ngroups:\n  all:\n    org: specsnl\n    skip_archive: true\n",
			want: `unknown config key: line 5: "skip_archive" in group "all" — did you mean "skip_archived"?`,
		},
		{
			name: "label, named",
			yaml: "version: 1\nlabels:\n  - name: bug\n    color: d73a4a\n    desciption: broken\n",
			want: `unknown config key: line 5: "desciption" in label "bug" — did you mean "description"?`,
		},
		{
			name: "label, unnamed",
			yaml: "version: 1\nlabels:\n  - color: d73a4a\n  - colour: d73a4b\n",
			want: `unknown config key: line 4: "colour" in label 2 — did you mean "color"?`,
		},
		{
			name: "rename",
			yaml: "version: 1\nrenames:\n  - from: bug\n    too: \"type: bug\"\n",
			want: `unknown config key: line 4: "too" in rename "bug" — did you mean "to"?`,
		},
		{
			name: "merged mapping",
			yaml: "version: 1\nx-base: &base\n  org: specsnl\n",
			want: `unknown config key: line 2: "x-base" at the top level`,
		},
		{
			name: "key inside a merged mapping",
			yaml: "version: 1\ngroups:\n  a: &a\n    org: specsnl\n  b:\n    <<: *a\n    exlude: [x]\n",
			want: `unknown config key: line 7: "exlude" in group "b" — did you mean "exclude"?`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.yaml))
			if !errors.Is(err, labelsync.ErrUnknownConfigKey) {
				t.Fatalf("Parse() error = %v, want ErrUnknownConfigKey", err)
			}

			if labelsync.KindOf(err) != "unknown_config_key" {
				t.Errorf("KindOf() = %q, want unknown_config_key", labelsync.KindOf(err))
			}

			if err.Error() != tc.want {
				t.Errorf("Parse() error =\n  %s\nwant\n  %s", err, tc.want)
			}
		})
	}
}

func TestParse_KnownKeysLoad(t *testing.T) {
	const doc = `version: 1
defaults:
  groups: [all]
groups:
  self:
  base: &base
    org: specsnl
    include: ["a*"]
    exclude: ["b*"]
    skip_archived: false
    skip_forks: false
    visibility: public
  merged:
    <<: *base
  named:
    repos: [specsnl/labelsync]
  personal:
    user: someone
  all:
    include_groups: [base, named]
renames:
  - from: bug
    to: "type: bug"
labels:
  - name: "type: bug"
    color: d73a4a
    description: Something is broken
    groups: [all]
`

	cfg, err := Parse([]byte(doc))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}

	if got := cfg.Groups["merged"].Visibility; got != VisibilityPublic {
		t.Errorf("merged group visibility = %q, want public", got)
	}

	if _, ok := cfg.Groups["self"]; !ok {
		t.Error("bare group self was dropped")
	}
}

func TestParse_EmptyDocument(t *testing.T) {
	cfg, err := Parse(nil)
	if err != nil {
		t.Fatalf("Parse(nil) error = %v", err)
	}

	if cfg.Version != 0 || len(cfg.Labels) != 0 {
		t.Errorf("Parse(nil) = %+v, want a zero config", cfg)
	}
}

// TestYAMLFields pins the keys each section accepts. The set is derived from
// the struct tags, so a field added without a tag, or renamed in one place
// only, shows up here as a changed list rather than as a key the file can no
// longer use.
func TestYAMLFields(t *testing.T) {
	tests := []struct {
		typ  reflect.Type
		want []string
	}{
		{reflect.TypeFor[Config](), []string{"defaults", "groups", "labels", "renames", "version"}},
		{reflect.TypeFor[Defaults](), []string{"groups"}},
		{reflect.TypeFor[Group](), []string{
			"exclude", "exclude_topics", "include", "include_groups", "org", "repos",
			"skip_archived", "skip_forks", "topics", "user", "visibility",
		}},
		{reflect.TypeFor[Label](), []string{"color", "description", "groups", "name"}},
		{reflect.TypeFor[Rename](), []string{"from", "to"}},
	}

	for _, tc := range tests {
		t.Run(tc.typ.Name(), func(t *testing.T) {
			var got []string

			for key := range yamlFields(tc.typ) {
				got = append(got, key)
			}

			slices.Sort(got)

			if !slices.Equal(got, tc.want) {
				t.Errorf("yamlFields(%s) = %v, want %v", tc.typ.Name(), got, tc.want)
			}

			for field := range tc.typ.Fields() {
				if field.IsExported() && field.Tag.Get("yaml") == "" {
					t.Errorf("%s.%s has no yaml tag", tc.typ.Name(), field.Name)
				}
			}
		})
	}
}

func TestClosestKey(t *testing.T) {
	fields := yamlFields(reflect.TypeFor[Group]())

	tests := []struct {
		unknown string
		want    string
	}{
		{"topic", "topics"},
		{"tags", ""},
		{"Org", "org"},
		{"skip_fork", "skip_forks"},
		{"includes", "include"},
		{"visibilty", "visibility"},
		{"owner", ""},
	}

	for _, tc := range tests {
		t.Run(tc.unknown, func(t *testing.T) {
			if got := closestKey(tc.unknown, fields); got != tc.want {
				t.Errorf("closestKey(%q) = %q, want %q", tc.unknown, got, tc.want)
			}
		})
	}
}

func TestEditDistance(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"", "", 0},
		{"org", "org", 0},
		{"org", "", 3},
		{"topic", "topics", 1},
		{"exlude", "exclude", 1},
		{"kitten", "sitting", 3},
		{"désc", "desc", 1},
	}

	for _, tc := range tests {
		t.Run(strings.Join([]string{tc.a, tc.b}, "→"), func(t *testing.T) {
			if got := editDistance(tc.a, tc.b); got != tc.want {
				t.Errorf("editDistance(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
			}
		})
	}
}
