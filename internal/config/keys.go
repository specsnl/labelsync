package config

import (
	"fmt"
	"reflect"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/specsnl/labelsync/internal/labelsync"
)

// mergeTag is the resolved tag of a YAML merge key ("<<").
const mergeTag = "!!merge"

// maxSuggestionDistance is how far a misspelt key may be from a known one for
// the error to suggest it. Two edits catch a dropped, doubled, or swapped
// letter without suggesting "user" for "url".
const maxSuggestionDistance = 2

// checkKeys rejects any mapping key in the document that no field of the Go
// type it decodes into declares.
//
// It walks the node tree rather than relying on yaml.v3's KnownFields, because
// KnownFields does not reach through a custom UnmarshalYAML: Group and Groups
// decode through nodes, so a typo inside a group would still be dropped. One
// walk over the tree covers every level the same way, and knows enough about
// where it is to name the group or label in the message.
func checkKeys(doc *yaml.Node) error {
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return nil
	}

	return checkNode(doc.Content[0], reflect.TypeFor[Config](), "at the top level")
}

func checkNode(node *yaml.Node, typ reflect.Type, where string) error {
	node = resolveAlias(node)

	switch typ.Kind() {
	case reflect.Struct:
		return checkMapping(node, typ, where)

	case reflect.Slice:
		if node.Kind != yaml.SequenceNode {
			return nil
		}

		for i, item := range node.Content {
			if err := checkNode(item, typ.Elem(), itemWhere(where, i, resolveAlias(item))); err != nil {
				return err
			}
		}

	case reflect.Map:
		if node.Kind != yaml.MappingNode {
			return nil
		}

		for i := 0; i+1 < len(node.Content); i += 2 {
			if err := checkNode(node.Content[i+1], typ.Elem(), entryWhere(where, node.Content[i].Value)); err != nil {
				return err
			}
		}

	default:
	}

	return nil
}

// checkMapping checks one mapping against the struct it decodes into. A node
// of the wrong shape is left alone: the decoder reports that with a better
// message than this walk could.
func checkMapping(node *yaml.Node, typ reflect.Type, where string) error {
	if node.Kind != yaml.MappingNode {
		return nil
	}

	fields := yamlFields(typ)

	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]

		if key.ShortTag() == mergeTag {
			if err := checkMerge(value, typ, where); err != nil {
				return err
			}

			continue
		}

		field, ok := fields[key.Value]
		if !ok {
			return unknownKey(key, where, fields)
		}

		if err := checkNode(value, field, fieldWhere(where, key.Value)); err != nil {
			return err
		}
	}

	return nil
}

// checkMerge checks the mappings a "<<" key merges in, which land in the same
// struct as the mapping holding it.
func checkMerge(value *yaml.Node, typ reflect.Type, where string) error {
	value = resolveAlias(value)

	if value.Kind != yaml.SequenceNode {
		return checkMapping(value, typ, where)
	}

	for _, item := range value.Content {
		if err := checkMapping(resolveAlias(item), typ, where); err != nil {
			return err
		}
	}

	return nil
}

// writtenKeys returns the keys a mapping sets, including the ones it merges in
// through "<<".
func writtenKeys(node *yaml.Node) map[string]bool {
	keys := make(map[string]bool)

	var collect func(node *yaml.Node)

	collect = func(node *yaml.Node) {
		node = resolveAlias(node)

		switch node.Kind {
		case yaml.SequenceNode:
			for _, item := range node.Content {
				collect(item)
			}

		case yaml.MappingNode:
			for i := 0; i+1 < len(node.Content); i += 2 {
				if node.Content[i].ShortTag() == mergeTag {
					collect(node.Content[i+1])

					continue
				}

				keys[node.Content[i].Value] = true
			}

		default:
		}
	}

	collect(node)

	return keys
}

func resolveAlias(node *yaml.Node) *yaml.Node {
	for node.Kind == yaml.AliasNode && node.Alias != nil {
		node = node.Alias
	}

	return node
}

// yamlFields maps every key a struct accepts to the type its value decodes
// into. The keys come from the yaml tags, so the set of known keys can never
// drift from the fields that would actually receive them.
func yamlFields(typ reflect.Type) map[string]reflect.Type {
	fields := make(map[string]reflect.Type, typ.NumField())

	for field := range typ.Fields() {
		if !field.IsExported() {
			continue
		}

		name, _, _ := strings.Cut(field.Tag.Get("yaml"), ",")

		switch name {
		case "-":
			continue
		case "":
			name = strings.ToLower(field.Name)
		}

		fields[name] = field.Type
	}

	return fields
}

func unknownKey(key *yaml.Node, where string, fields map[string]reflect.Type) error {
	err := fmt.Errorf("%w: line %d: %q %s", labelsync.ErrUnknownConfigKey, key.Line, key.Value, where)

	if suggestion := closestKey(key.Value, fields); suggestion != "" {
		err = fmt.Errorf("%w — did you mean %q?", err, suggestion)
	}

	return err
}

// closestKey returns the known key nearest to the unknown one, or "" when none
// is close enough to be the key that was meant. Ties go to the alphabetically
// first key, so the suggestion is the same on every run.
func closestKey(unknown string, fields map[string]reflect.Type) string {
	best, bestDistance := "", maxSuggestionDistance+1

	for key := range fields {
		distance := editDistance(strings.ToLower(unknown), key)

		if distance < bestDistance || (distance == bestDistance && key < best) {
			best, bestDistance = key, distance
		}
	}

	if bestDistance > maxSuggestionDistance {
		return ""
	}

	return best
}

// editDistance is the Levenshtein distance between two strings, in runes.
func editDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	curr := make([]int, len(rb)+1)

	for j := range prev {
		prev[j] = j
	}

	for i := 1; i <= len(ra); i++ {
		curr[0] = i

		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}

			curr[j] = min(prev[j]+1, curr[j-1]+1, prev[j-1]+cost)
		}

		prev, curr = curr, prev
	}

	return prev[len(rb)]
}

// fieldWhere describes where a field's value sits, for the levels that are a
// single mapping rather than a list or a map of them.
func fieldWhere(parent, key string) string {
	switch key {
	case "defaults":
		return "in defaults"
	case "groups", "labels", "renames":
		return key
	default:
		return parent
	}
}

// entryWhere describes one entry of a map-shaped section. The only one is
// groups, keyed by group name.
func entryWhere(section, name string) string {
	if section == "groups" {
		return fmt.Sprintf("in group %q", name)
	}

	return section
}

// itemWhere describes one item of a list-shaped section, by the field a reader
// would recognise it by where there is one, and by position otherwise.
func itemWhere(section string, index int, item *yaml.Node) string {
	singular, by := strings.TrimSuffix(section, "s"), ""

	switch section {
	case "labels":
		by = "name"
	case "renames":
		by = "from"
	default:
		return section
	}

	if value := scalarValue(item, by); value != "" {
		return fmt.Sprintf("in %s %q", singular, value)
	}

	return fmt.Sprintf("in %s %d", singular, index+1)
}

func scalarValue(mapping *yaml.Node, key string) string {
	if mapping.Kind != yaml.MappingNode {
		return ""
	}

	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key && mapping.Content[i+1].Kind == yaml.ScalarNode {
			return mapping.Content[i+1].Value
		}
	}

	return ""
}
