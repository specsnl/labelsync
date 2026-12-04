---
title: Configuration
weight: 6
---

`internal/config` turns a YAML file into the structs every later stage reads. It is deliberately one
concern per file:

| File          | Concern                                            |
|---------------|----------------------------------------------------|
| `config.go`   | Find the file, parse it, normalise it              |
| `validate.go` | The rules in the design's validation table         |
| `resolve.go`  | Groups → selectors, and every rule about the graph |
| `scaffold.go` | The starter config `labelsync init` writes         |
| `export.go`   | Labels back out as a config file                   |

Nothing in the package touches the network, and nothing in `config.go` rejects a config: an
invalid colour parses into the struct exactly as written and is `validate.go`'s answer to give.
Splitting it that way keeps the error a user sees attached to the rule it broke rather than to a
decoder.

## Finding the file

```go
func Find(explicit string) (string, error)      // path only
func Load(explicit string) (*Config, error)     // Find + LoadFile
func LoadFile(path string) (*Config, error)     // read + Parse + Validate, records Config.Path
func Parse(data []byte) (*Config, error)        // decode + normalise, no I/O, no rules
func (*Config) Validate() error                 // every rule, offline, first failure wins
```

`Parse` is the one entry point that stops short of validating, which is what lets the
normalisation tests drive fragments that were never meant to be whole files. Everything a user can
reach goes through `LoadFile`, so a `*Config` that reaches the planner has passed every rule and
no later stage re-asks whether a colour is hex.

`Find` resolves in this order:

1. `explicit` — the `--config` value, when one was given
2. `labels.yml` or `labels.yaml` in the working directory
3. `labels.yml` or `labels.yaml` under `ConfigDir()` — `$XDG_CONFIG_HOME/labelsync`

A `--config` value naming a **directory** is searched the same way as the other two, so
`--config ~/.config/labelsync` and `--config ~/.config/labelsync/labels.yml` both work.

Two outcomes are sentinels, wrapped with `%w` so `KindOf` can name them in JSON output:

| Situation                                     | Sentinel                 |
|-----------------------------------------------|--------------------------|
| Both spellings in the same directory          | `ErrAmbiguousConfigFile` |
| No config file at the path, or in any of them | `ErrConfigNotFound`      |

Ambiguity is checked **per directory, while searching it**. A working directory holding both
spellings is an error even though the XDG directory holds a perfectly good file — a run whose
config depends on which name the tool happened to look at first is worse than a run that stops.
This is the rule specs-cli applies to `project.yml` / `project.yaml`.

### Unknown keys

`Parse` decodes into a `yaml.Node` first and walks it before anything is decoded into a `Config`.
Every mapping key has to be one that the Go type it lands in declares, at every level — top level,
`defaults`, each group, each label, each rename — or the parse fails with `ErrUnknownConfigKey`,
the line, and where the key sits:

```text
labels.yml: unknown config key: line 5: "skip_archive" in group "all" — did you mean "skip_archived"?
```

A key that is dropped silently is not harmless here. A misspelt filter widens a group, and a wider
group is more repositories written to: `topic: docker` under an `org:` would select the whole org.

The known keys come from the structs' `yaml` tags (`yamlFields` in `keys.go`), so they cannot drift
from the fields that would receive them, and a test pins the set per section. The suggestion is the
known key within two edits of the unknown one, ties broken alphabetically so it is stable.

The walk exists because yaml.v3's `KnownFields` does not reach through a custom `UnmarshalYAML`:
`Groups` and `Group` decode through nodes, so a typo inside a group — the case that matters most —
would still be dropped. Aliases are followed and `<<` merge keys are checked against the mapping
they merge into.

A YAML syntax error is not one of the run's failure modes and carries no sentinel. It is wrapped
with the file it came from, so `KindOf` returns `""` and the message still says where to look.

## The JSON Schema

`internal/config/schema/v1.json` describes the config for editors. It is embedded (`Schema()`),
printed by `labelsync schema`, and published at `SchemaURL` — the docs site mounts the same
directory into `static/schema`, so the copy a binary prints and the one the URL serves are one
file. `init` and `export` write `SchemaModeline` as the first line of what they produce, which is
the comment yaml-language-server reads to find it. A `$schema:` key would not do: it is a key the
loader does not know.

The schema is an **aid, not a second validator**. It carries what a schema can say — every key with
a description, `additionalProperties: false` everywhere, the `visibility` enum, the defaults, the
colour pattern, the description bound — and leaves the cross-field rules (one source per group,
known groups, cycles, renames) to `validate.go` and `resolve.go`. It is never *stricter* than the
loader: a name is not bounded there, because the loader measures it after trimming.

A drift test walks the `yaml` tags of every config struct and compares them to the schema's
properties both ways, so a field cannot be added to the config without the schema learning about
it. A group is typed `["object", "null"]` rather than `anyOf` the two, because a bare `self:` is
valid and an `anyOf` turns a misspelt key into "not valid under any of the given schemas".

## Normalisation

`Parse` normalises before it returns, so no later stage has to ask whether a colour still has its
`#` or whether a label's groups have been filled in.

| Input                                             | Normalised to                                         |
|---------------------------------------------------|-------------------------------------------------------|
| `color: "#D73A4A"`                                | `d73a4a` — one leading `#` stripped, then lowercased  |
| `name: "  type: bug  "`                           | `type: bug` — trimmed                                 |
| `from` / `to` in a rename                         | Trimmed, because they are matched against label names |
| A label with no `groups`                          | A copy of `defaults.groups`                           |
| A group with no `skip_archived`                   | `true`                                                |
| A group with no `skip_forks`                      | `true`                                                |
| A group with no `visibility`                      | `all`                                                 |
| `topics` / `exclude_topics: [" Docker ", docker]` | `[docker]` — trimmed, lowercased, and deduplicated    |

Only **one** leading `#` is stripped: `##abc` normalises to `#abc`, which is invalid, which is the
point. Normalisation tidies, it never repairs — a repaired colour would silently apply a colour
the file does not name.

Inherited groups are **cloned per label** rather than aliased to the one `defaults.groups` slice.
Sharing a backing array across every defaulted label is the kind of thing that works until the
first stage that filters a label's groups in place.

### Why group defaults are applied while decoding

`skip_archived` and `skip_forks` default to `true`, which cannot be done after decoding: once the
struct is filled in, an explicit `skip_archived: false` and an omitted `skip_archived` are both
`false` and nothing can tell them apart. So `Group.UnmarshalYAML` decodes over a defaulted value
instead of over a zero one.

That alone is not quite enough. A group written as a bare key —

```yaml
groups:
  self:
```

— is a YAML null, and `yaml.v3` resolves a null to the zero value *without* consulting the
target's own `UnmarshalYAML`. The defaults would be zeroed straight back out. `Groups` therefore
has a decoder of its own that walks the mapping entry by entry and hands a null entry the defaults
directly. Both paths are pinned by tests.

### Descriptions

`Label.Description` is a plain `string`, not a `*string`, and that is a decision rather than an
omission. The design defines descriptions as **authoritative**: omitting one *clears* the remote
description. An omitted description and an explicitly empty one therefore describe the same
desired state, and nothing downstream would do anything different with the distinction.

If a future mode ever means "leave descriptions alone", that is the change that introduces the
pointer — not this one.

## Validation

`Validate` runs on an already normalised `Config`, entirely offline, and returns the **first**
broken rule wrapped in its sentinel. Every rule is a rule GitHub would enforce anyway — validating
locally turns a `422` discovered partway through a run into a message that names the line to fix,
before a single request is sent.

| Rule                                                                                 | Sentinel                      | Checked in                |
|--------------------------------------------------------------------------------------|-------------------------------|---------------------------|
| Every key is one labelsync knows, at every level                                     | `ErrUnknownConfigKey`         | `keys.go`, during `Parse` |
| `version` is present and equals `SchemaVersion`                                      | `ErrUnsupportedConfigVersion` | `validate.go`             |
| At least one label is defined                                                        | `ErrEmptyConfig`              | `validate.go`             |
| Label names are unique, compared case-insensitively                                  | `ErrDuplicateLabelName`       | `validate.go`             |
| Colours are unique globally, across every label                                      | `ErrDuplicateLabelColor`      | `validate.go`             |
| Colour is 6 hex digits                                                               | `ErrInvalidColor`             | `validate.go`             |
| Description is ≤ 100 code points                                                     | `ErrDescriptionTooLong`       | `validate.go`             |
| Label name is 1–50 code points, measured after trimming                              | `ErrInvalidLabelName`         | `validate.go`             |
| Label name is not emoji only                                                         | `ErrInvalidLabelName`         | `validate.go`             |
| Every group a label or `defaults.groups` names exists                                | `ErrUnknownGroup`             | `validate.go`             |
| Every group has exactly one source                                                   | `ErrAmbiguousGroupSource`     | `resolve.go`              |
| A `repos` group writes no filter key                                                 | `ErrInvalidGroupFilter`       | `resolve.go`              |
| Every topic is one GitHub could hold                                                 | `ErrInvalidTopic`             | `resolve.go`              |
| No topic is both required and excluded                                               | `ErrInvalidGroupFilter`       | `resolve.go`              |
| A filtered composite reaches no `repos` group; levels agree on visibility and topics | `ErrInvalidGroupFilter`       | `resolve.go`              |
| Every group `include_groups` names exists                                            | `ErrUnknownGroup`             | `resolve.go`              |
| `include_groups` has no cycle                                                        | `ErrCyclicGroup`              | `resolve.go`              |
| `repos` entries are `owner/repo`                                                     | `ErrInvalidRepoRef`           | `resolve.go`              |
| Rename `to` targets a configured label; no chained renames                           | `ErrInvalidRename`            | `validate.go`             |
| Rename `from` is not itself a configured label name                                  | `ErrInvalidRename`            | `validate.go`             |

**The first failure wins**, rather than a collected list. A config file is edited by hand and
re-run in a second, and most of the errors in a collected list are knock-on effects of the first
one. Map iteration is sorted before it is walked, so a file with two problems always reports the
same one.

### The group rules live in `resolve.go`, and `Validate` reaches them through it

Six of the rules above are about the group graph, and `Validate` does not implement any of them:
`validateGroups` calls `Resolve("")` and returns its error. Resolution has to establish all six
before it can produce a single selector — a group with two sources has no one source to resolve, a
cycle cannot be flattened, a `repos` entry has to parse before it can be matched — so a copy in
`validate.go` would be a second implementation of a rule that already exists.

It *was* a second implementation, and the two drifted: one printed a cycle as `a → b → a` and the
other as `a -> b -> a`, and since `Validate` runs first, the message the docs promised was one no
user ever saw. `ParseRepoRef` is the single judge of a reference for the same reason — a `repos:`
entry in the file and a `--repo` on the command line are then held to one rule rather than to two
that agree until they don't. The messages a user sees for these six are pinned by a test that says
so.

The login passed to `Resolve` is empty, because none of the six rules depends on who the token
belongs to — it only picks which of the two `user` endpoints a selector will use, and the
resolution `Validate` builds is discarded. The caller that wants selectors resolves again once the
authenticated login is known, which also means the `visibility: private` warning is raised by the
run rather than swallowed by validation.

### The bounds count Unicode code points

`utf8.RuneCountInString`, never `len()`. A 100-emoji description is 400 bytes and 200 UTF-16
units, and GitHub accepts it; a byte-counting bound would reject it as though it were four times
too long — while passing every ASCII test written to check it. Not grapheme clusters either: a ZWJ
family emoji spends 5 of the 100. This was measured against the live API rather than assumed, and
overflow is a `422` rather than a truncation, so the bounds mirror the API instead of being
stricter than it.

Names are compared and measured **after trimming**, because GitHub stores names trimmed.
A name with a stray trailing space would otherwise produce a diff that never converges.

### Emoji are permitted in a name, never as the whole of one

GitHub rejects `🐛` with `name must contain more than native emoji`, and accepts `🐛 bug`. The
check strips emoji, variation selectors, zero-width joiners, and whitespace, and asks whether
anything is left — so `🐛 🐞` is as emoji-only as `🐛🐞` is. The range table behind it deliberately
errs towards *not* matching: a pictograph it misses lets an emoji-only name through to an
apply-time `422`, whereas one it wrongly matched would reject a name GitHub would have taken.

### Colour uniqueness is global

Two labels in groups that never share a repository could reuse a colour without ever colliding.
Global uniqueness is checked anyway, because it needs no group resolution, holds offline, and is a
rule a user can keep in their head. It is deliberately conservative and there is a comment in
`validate.go` saying so, because it looks like something worth "fixing".

### Renames are compared case-insensitively too

A label's identity is case-insensitive, so both rename rules use the same fold as
`ErrDuplicateLabelName`:

- **`to` targets a configured label** — the rename has to land on something the config declares,
  in any casing.
- **`from` is not itself a configured label** — which rejects a case-only rename such as
  `bug` → `Bug`. That is the right outcome rather than a limitation: casing drift needs no rename
  entry, because step 5 of the reconciliation algorithm converges it on its own.

Two further rules fall out of the same map: the same `from` renamed twice, and two renames onto
one name — the second of which would collide with the label the first just created. Chained
renames cannot survive the two rules above, since the middle name would have to be a configured
label and not one at once; the chain is checked explicitly all the same, so the message names the
chain rather than leaving the user to work out why the middle name is the one being complained
about.

## The scaffold

```go
func Scaffold() []byte
```

The starter config `labelsync init` writes lives here, in `scaffold.yml`, embedded with
`go:embed`. Two consequences, and both are the reason it is not a string literal in
`internal/cmd`:

- **It is a `.yml` file while it is being edited**, so the comments in it — which are most of its
  value, and the first thing a user meets — read as YAML rather than as an escaped Go string.
- **It is held to the same rules as any other config file.** `catalogue_test.go` runs it through
  `Parse` + `Validate` alongside the repository's own `labels.yml`, under one set of property
  assertions. `init` therefore cannot emit a config the very next command rejects, and the worked
  example cannot drift away from the real file into demonstrating something different.

`Scaffold` returns a copy. The embedded bytes are package state for the life of the process, and a
caller that sliced into them would change what every later call returns.

The file is a worked example rather than the smallest thing that validates: an `org` group and a
`repos` group, `defaults.groups`, a rename, and a label that names groups of its own to contrast
with the default. A test asserts each of those is still in there, because "the scaffold
demonstrates the sections" is a claim the documentation makes and an edit could quietly withdraw.

## Export

```go
func Export(repo string, labels []Label) ([]byte, error)
func DuplicateColors(labels []Label) map[string][]string
```

`export.go` renders labels *back* into a config file, and it lives next to the loader for one
reason: it has to normalise the same way. Colours go through the same `normalizeColor`, names are
trimmed the same way, so `export` → load → `export` is a fixed point rather than a churn of
incidental spelling changes. A test asserts exactly that.

The output is built as a `yaml.Node` tree rather than by marshalling a `Config`, because the
comments are half of what it is for — the header explaining that descriptions are authoritative,
and the annotation on a shared colour. Marshalling a struct produces the same data and none of the
prose. Every scalar is double-quoted, which is not decoration: a colour like `123456` is a string
the loader wants and an integer YAML would otherwise hand it, and a label named `no` is a boolean.

It emits a `groups` section naming the repository and a `defaults.groups` pointing at it. A config
with no groups parses, validates, and then selects nothing — a file that is only usable after an
edit nothing told the user to make.

**A duplicate colour is flagged, not repaired.** Colour uniqueness is a config-file rule, and a
repository is under no obligation to satisfy it. The export carries both labels as they are, with a
comment on each naming the other, and the command warns on stderr as well — a redirected export is
a file nobody reads until the next run rejects it with `duplicate_label_color`. Inventing a
different colour would export a file that no longer describes the repository it came from, and
choosing which of the two to change is the one decision this cannot make.

Exporting a repository with no labels fails with `ErrEmptyConfig`: the file it would write declares
no labels, which is precisely the rule the loader would reject it by, so it fails now rather than
as a puzzle on the next run.

## Resolution

`resolve.go` turns the `groups` section into **selectors**, not repository lists:

```go
func (c *Config) Resolve(authenticatedUser string) (*Resolution, error)

func (r *Resolution) Selectors() []Selector          // the enumeration work list
func (r *Resolution) SelectorsFor(group string) []Selector
func (r *Resolution) Matches(group string, repo Repo) bool
func (r *Resolution) Groups(repo Repo) []string      // the groups that select repo
func (r *Resolution) Desired(repo Repo) []Label      // the resolution rule
func (r *Resolution) Warnings() []Warning
```

A repository list would need the network, and the network is what would make composition, cycle
detection, and glob precedence untestable without an HTTP mock. So a `Selector` carries everything
an enumerator needs to *list* repositories — kind, owner, filters — and everything `Matches` needs
to decide whether a repository it was handed *belongs*. Enumeration itself lives in
`internal/github`.

`Repo` is a plain struct — owner, name, and the four facts the filters look at (`Archived`,
`Fork`, `Private`, `Topics`), plus `HasIssues`, which no filter looks at. That is what lets the same rule
judge a repository the API listed and a repository `--repo` named directly.

`Matches` has a second form that answers with its reasoning:

```go
func (s Selector) Matches(repo Repo) bool   // belongs?
func (s Selector) Reject(repo Repo) string  // "" when it belongs, otherwise which filter removed it
```

`Matches` *is* `Reject(repo) == ""`. One function rather than two, because `labelsync groups` prints
the reasons and a reason that disagreed with the verdict would send a reader to the wrong line of
their config. The strings are prose for a human — `archived, and skip_archived is on` — and nothing
branches on them.

`HasIssues` is carried rather than acted on: repository-scoped label endpoints are ungated on it,
so a repository with issues disabled syncs normally, and the value exists only so the diff can
*note* it. Enumeration is the only place it enters the program. An explicit `repos:` entry is never
enumerated, so its `Archived`, `Fork`, `Private`, `Topics` and `HasIssues` are all unknown — nothing
may treat them as authoritative for one, and nothing does: a `repos` selector judges by name alone.

A `sync --repo` target is the other repository nobody enumerated, and an `org` or `user` selector
*does* judge it on those facts. `Resolution.NeedsLookup` says when that matters — some selector for
the repository's owner filters on archived, fork, visibility, or topics (`Selector.NeedsMetadata`)
— and the run then reads the repository once before judging it; see
[GitHub client § The `--repo` exception]({{< ref "./github-client.md#the---repo-exception-lookuprepos" >}}).

That is why `HasIssues` is a `*bool` while the filter flags are plain: `nil` is *not known*. A plain
bool would make every repository the config names outright look like one with issues disabled, and
the note would be about nothing. `ParseRepoRef` is the one place a reference is judged, so a
`repos:` entry and a `--repo` are held to the same rule: whitespace *around* either half is trimmed,
because `specsnl / labelsync` says which repository it means, and anything outside GitHub's own
character set — a space or a colon *inside* a half — is `ErrInvalidRepoRef`. A dot is inside that
set, so `docs.example.com` is a name and a trailing `.git` is taken literally rather than stripped.

Every rule in this section is one a user meets through `Validate`, which is the only caller that
runs before a selector is wanted. Resolution owns them because it cannot proceed without them; see
[the group rules live in `resolve.go`](#the-group-rules-live-in-resolvego-and-validate-reaches-them-through-it).

### One source, then composition

Every group sets **exactly one** of `org`, `user`, `repos`, or `include_groups`. Two is
`ErrAmbiguousGroupSource`, and so is none: a group that says nothing is no less ambiguous than one
that says two things, and the message names the group and what it set — `group "a" sets org and
user`, or `group "a" sets none of them`.

`include_groups` is flattened during resolution, so no kind survives for it — a composed group
resolves to the selectors of the groups it reaches. `Selectors()` is the enumeration work list: the
**leaf** selectors, as their own groups define them, one per group, so there are no repeated walks
however many composed groups point at the same org.

### Filters on a composed group are pushed down

A composed group may set filters, and `flatten` ANDs them onto a **copy** of every selector it
reaches (`narrow`):

| Filter                                | Combined as                                                        |
|---------------------------------------|--------------------------------------------------------------------|
| `include`                             | Another glob set in `NarrowedIncludes`; one has to match per level |
| `exclude`, `topics`, `exclude_topics` | Union                                                              |
| `skip_archived`, `skip_forks`         | OR                                                                 |
| `visibility`                          | Intersection; `public` with `private` is `ErrInvalidGroupFilter`   |

Every rule narrows and none widens, which is the property the rest leans on: a narrowed copy
selects a subset of its leaf. Enumeration therefore lists each leaf once, and every selector —
narrowed or not — judges that listing again (`github.Narrow`). A copy keeps its leaf's `Group`, so
`Leaves` can map any selector back to what has to be listed, and `Matches` for the composed group
reads its own narrowed copies.

Only the keys the composite **wrote** are pushed, from the record `Group.UnmarshalYAML` keeps.
Pushing its defaults would make `skip_forks: true` — the default nobody wrote — override a child's
`skip_forks: false`. A written `false` on a composite changes nothing, because OR with `false` is
the child's own value: a composite narrows, it cannot widen.

A filtered composite that reaches a `repos` group, directly or through nesting, is
`ErrInvalidGroupFilter` with the chain — `outer -> mid -> backend` — because a named repository is
never filtered, however it is reached. So is a topic one level requires and another excludes.

Deduplication inside a composite compares whole selectors, not the group they came from: a diamond
can reach one leaf narrowed two different ways (`php` and `node` both including `org`, with
different topics), and the composite selects what either copy does.

Composition is a DFS with two states rather than one:

| Situation                           | Meaning   | Result                                                      |
|-------------------------------------|-----------|-------------------------------------------------------------|
| A group reached twice, already done | A diamond | Contributes its selectors once, unless narrowed differently |
| A group reached while still open    | A cycle   | `ErrCyclicGroup`                                            |

The cycle error names the whole chain — `a -> b -> c -> a`, with ASCII arrows — because the group it
was *noticed* at is rarely the one the reader has to change. A group named in `include_groups` that
does not exist is `ErrUnknownGroup` here; a *label* naming a group that does not exist is
`validate.go`'s to report, since a label is not part of the graph and simply selects nothing.

### Filters

`include` is an allowlist and `exclude` a denylist applied after it, both through
`github.com/danwakefield/fnmatch` and both against the **repository name only**, never
`owner/repo`. An empty `include` means everything, which is why the two cannot collapse into one
pass. Matching is case-insensitive (`FNM_CASEFOLD`), because GitHub's repository names are:
`owner/Repo` and `owner/repo` address the same repository, so a case-sensitive pattern would
include or exclude it depending on how the API happened to spell it.

`topics` is a list, and a repository has to carry **every** topic in it: the filter narrows, as each
of the others does. Any-of is composition — two groups, and a third with `include_groups` over both
— rather than a second mode of the same key. Topics are lowercased, trimmed, and deduplicated during
normalisation, because GitHub stores a topic only in lowercase; matching is case-insensitive anyway,
so a topic the API returned in another case still counts. A topic outside GitHub's own rule
(`^[a-z0-9][a-z0-9-]{0,49}$`) is `ErrInvalidTopic`: no repository could carry it, so the group would
select nothing. The reason a repository was dropped names the first topic it lacks —
`missing topic: php`.

`exclude_topics` is the other direction: a repository carrying **any** of them is dropped, checked
after `topics`, with the reason `excluded topic: deprecated`. It is normalised and validated the same
way. A topic both required and excluded is `ErrInvalidGroupFilter` rather than a group that quietly
selects nothing — the comparison happens after normalisation, so `docker` and `Docker` collide.

Filters — the globs, `skip_archived`, `skip_forks`, `visibility`, `topics`, `exclude_topics` —
apply to `org` and `user` selectors, and reach them from a composed group by being pushed down. A `repos` entry names a repository outright and carries none of them: a filter that
silently dropped a repository the config asked for by name is a surprise, not a safety net.

A filter *written* on a `repos` group is therefore `ErrInvalidGroupFilter` (`checkGroupFilters`,
next to `checkGroupSource`), rather than a key that is accepted and then does nothing. Only keys
the file wrote count: `skip_archived` and `skip_forks` default to `true` on every group, so the
check cannot look at the decoded values. `Group.UnmarshalYAML` records the keys the mapping set —
including those merged in through `<<` — and the check asks that record. The schema carries the
same rule as an `if`/`then`, and a test holds its list to `filterKeys`.

### The `user` split

`user` has two endpoints, and which one applies is a property of the *config*, not of the API call:

| Value                  | Endpoint                            | Sees        |
|------------------------|-------------------------------------|-------------|
| The authenticated user | `GET /user/repos?affiliation=owner` | Private too |
| Anybody else           | `GET /users/{user}/repos`           | Public only |

`Resolve` takes the authenticated login and records the decision as `Selector.AuthenticatedUser`,
so `internal/github` does not have to ask who the token belongs to a second time. An empty login —
authentication has not happened yet — resolves to "somebody else", the conservative answer.

Requesting `visibility: private` for anybody else therefore selects nothing at all. That is not an
error, because the config is well-formed, and it is not silence either: it comes back as a
`Warning`, which `Resolve` collects rather than prints. This package has no writer, and only the
caller knows whether the run is pretty or NDJSON.

### The resolution rule

> For repository *R*, the desired set is every label whose resolved groups contain *R*. If no group
> resolves to *R*, *R* is never touched.

`Desired` returns `nil` for a repository no group selects, and that answer must never be confused
with an empty config: for an unselected repository it means *leave it alone*, and in `prune` mode
the difference between the two readings is every label in the repository. The test suite pins the
case directly for that reason.

## Testing

- **Validation** is table-driven over every rule, each with a valid case and an invalid one,
  asserting the specific sentinel through `errors.Is` and that `KindOf` still names it through the
  wrapping. Cases are whole config files run through `Parse` rather than hand-built structs,
  because the rules assume normalisation has happened. The boundary cases the API probe measured
  are in there by name — a 100-code-point emoji description and a 101, a 50-code-point name mixing
  emoji and ASCII, an emoji-only name, and a name that is only within bounds once trimmed.
- **The schema** is held to the structs by the drift test, has to carry a description on every
  property, and is asserted to be the first line of both the scaffold and an export.
- **Push-down** is table-driven over each merge rule against one pair of leaves, including that an
  omitted key on the composite changes nothing, and that narrowing never reaches back into a leaf.
  A diamond narrowed two ways, every error with its full message and chain, and `Selectors()`
  returning the unnarrowed leaf are pinned on their own; the command tests assert an org shared by
  two narrowing composites is still listed once.
- **Unknown keys** are table-driven over every level, each case pinning the whole message — line,
  location, and suggestion — plus a file using every documented key, a bare group and a `<<`
  merge, which has to load. The accepted keys per section are pinned against the struct tags, and
  a struct field without a `yaml` tag fails that test.
- **Finding the file** is table-driven over every branch of the order, including both ambiguity
  cases and both not-found cases, with the working directory and `XDG_CONFIG_HOME` pointed at
  temporary directories. Every error case also asserts `KindOf` still names the sentinel through
  the wrapping.
- **The repository's own `labels.yml` and the `init` scaffold** go through one test, each loaded
  the way a user's config is — `LoadFile` for the catalogue, `Parse` + `Validate` for the embedded
  scaffold — so both have to pass the rules they claim to satisfy. The properties they rely on —
  globally unique colours, descriptions within the limit, every referenced group defined, every
  label in at least one group and carrying a description — are re-asserted directly against both,
  so neither a change to a rule nor an edit to either file can quietly cost one of them a property
  the documentation promises. The scaffold is additionally written to a temporary directory and
  read back through `LoadFile`, because being embedded correctly and reaching the disk correctly
  are two different claims.
- **Normalisation** is pinned by golden files: `testdata/*.yml` in, the normalised struct
  marshalled back to YAML out. A change to any defaulting or tidying rule shows up as a diff in
  the golden rather than as a subtly different plan several stages later.
- **The group rules' messages** are pinned by name — the ASCII cycle chain, both ambiguous-source
  wordings, and a bad reference naming its group — driven through `Validate`, because that is the
  call a user's failure comes from. The test says in as many words that a change to it is a change
  to this page and to the usage page.
- **Group resolution** is table-driven from YAML fragments, so a case reads as the config a user
  would have written: every source and every way of mixing them, composition and diamonds, the
  three shapes of cycle with the chain each one reports, glob precedence, the `skip_*` and
  `visibility` defaults, both sides of the `user` split — and, on its own, that a repository no
  group selects yields an empty desired set rather than an empty config.

```sh
task test:update   # rewrite the goldens, here and in every other golden package
```

---

The user-facing reference for every field is [Configuration file]({{< ref "../usage/configuration.md" >}}); the
design record, with the reasoning behind the schema, is
[design.md § Configuration](https://github.com/specsnl/labelsync/blob/main/docs/design.md#configuration).
