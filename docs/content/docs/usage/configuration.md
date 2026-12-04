---
title: Configuration file
weight: 2
---

One YAML file describes every label you want and which repositories should have them. It is the
source of truth: `labelsync` reconciles repositories towards it and never the other way round.

`labelsync init` writes a working example, and
[`labelsync export <owner/repo>`]({{< ref "./commands.md#labelsync-export" >}}) writes one from a repository that
already has labels — which is where to start if any of your repositories do. How the loader
implements all of this is in
[Architecture § Configuration]({{< ref "../architecture/configuration.md" >}}).

## Where the file is found

Without `--config`, the file is searched for in this order:

1. `./labels.yml` or `./labels.yaml` in the working directory
2. `$XDG_CONFIG_HOME/labelsync/labels.yml` (default `~/.config/labelsync/labels.yml`)

Both spellings in one directory is an error rather than a coin flip — in *either* directory, even
when the other one holds a perfectly good file. The ETag cache lives under
`$XDG_CACHE_HOME/labelsync` (default `~/.cache/labelsync`).

`--config` takes a file or a directory: `--config ./ops` searches `./ops` for both spellings, the
same way the working directory is searched.

## Editor support

The files `labelsync init` and `labelsync export` write start with a line that points editors at
the config's JSON Schema:

```yaml
# yaml-language-server: $schema=https://labelsync.specs.dev/schema/v1.json
```

Add the same line to a file you wrote by hand. With it, an editor completes keys, shows what each
one does on hover, and marks an unknown key or a malformed colour as you type.

| Editor                          | What it takes                                                                                 |
|---------------------------------|-----------------------------------------------------------------------------------------------|
| VS Code                         | The Red Hat YAML extension, which reads the line above                                        |
| Neovim, Helix, Zed              | `yaml-language-server`, which reads the line above                                            |
| IntelliJ IDEA, GoLand, PhpStorm | A mapping under *Settings → Languages & Frameworks → Schemas and DTDs → JSON Schema Mappings* |
| Offline                         | `labelsync schema > labels.schema.json`, and point the line at that file instead of the URL   |

The schema is an aid, not the judge: `labelsync` validates the file itself on every run, and also
checks what a schema cannot express — a group having exactly one source, a label naming a group
that exists, renames that land on a label.

labelsync is deliberately not in the [SchemaStore](https://www.schemastore.org/) catalogue, which
editors consult by file name. Other label tools use `labels.yml` too — `.github/labels.yml` is
common — and a catalogue entry would mark their files as invalid.

## A complete example

```yaml
version: 1

# ── Which repositories ────────────────────────────────────────────────
groups:
  specs-all:
    org: specsnl
    exclude: ["*-archive", "sandbox-*"]
    skip_archived: true          # default: true
    skip_forks: true             # default: true
    visibility: all              # all | public | private   (default: all)

  laravel:
    repos:
      - specsnl/example-website
      - specsnl/example-platform

  personal:
    user: Ilyes512
    include: ["boilr-*", "docker-php-*"]

  everything:
    include_groups: [specs-all, personal]

# ── Groups for labels that name none of their own ─────────────────────
defaults:
  groups: [specs-all]

# ── Renames, applied first, preserving issue/PR associations ──────────
renames:
  - from: "bug"
    to: "type: bug"
  - from: "enhancement"
    to: "type: feature"

# ── The labels ────────────────────────────────────────────────────────
labels:
  - name: "type: bug"
    color: "d73a4a"
    description: "Something isn't working"

  - name: "type: feature"
    color: "0e8a16"
    description: "New functionality"

  - name: "priority: high"
    color: "b60205"

  - name: "laravel"
    color: "ff2d20"
    description: "Laravel-specific"
    groups: [laravel, personal]
```

## Top-level keys

| Key        | Required | What it holds                                                    |
|------------|----------|------------------------------------------------------------------|
| `version`  | yes      | The schema version. `1` is the only accepted value               |
| `groups`   | yes      | Named repository selectors                                       |
| `labels`   | yes      | The labels themselves. At least one                              |
| `defaults` | no       | `groups:` — the groups a label with no `groups:` of its own gets |
| `renames`  | no       | `from` → `to` migrations, applied before anything else in a run  |

`version` has to be named rather than guessed: a file with no version is rejected, so a future
schema change can be introduced without having to infer which one an existing file meant.

## `labels`

| Field         | Type     | Required | Notes                                                                                            |
|---------------|----------|----------|--------------------------------------------------------------------------------------------------|
| `name`        | string   | yes      | 1–50 characters. Emoji permitted, but never *only* emoji. Colon-style markup (`:bug:`) permitted |
| `color`       | string   | yes      | 6 hex digits. A leading `#` is accepted and stripped; the value is lower-cased                   |
| `description` | string   | no       | Up to 100 characters. **Authoritative** — omitting it *clears* whatever the repository has       |
| `groups`      | []string | no       | Which groups get this label. When absent, `defaults.groups` applies                              |

**Descriptions are authoritative, and that is the one thing to know before a first run.** Omitting
`description` does not mean "leave it alone"; it means "the description is empty", and the next
sync makes it so. Run [`export`]({{< ref "./commands.md#labelsync-export" >}}) first and the descriptions you
already have are in the file, so this never happens by accident.

Both length bounds are GitHub's own and count **characters, not bytes** — a description of 100
emoji is exactly at the limit, the same as 100 letters.

Colours have to be **unique across the whole file**, not per repository. That is what lets the
planner treat a colour as an identity: an unconfigured label found sitting on a configured colour
is moved off it, onto a colour of its own from the
[generated palette]({{< ref "../architecture/palette.md" >}}).

## `groups`

A group has **exactly one** source — `org`, `user`, `repos`, or `include_groups`. Setting two is an
error, and so is setting none.

| Field            | Type     | Applies to | What it does                                                                        |
|------------------|----------|------------|-------------------------------------------------------------------------------------|
| `org`            | string   | source     | Every repository in an organisation                                                 |
| `user`           | string   | source     | Every repository owned by a user                                                    |
| `repos`          | []string | source     | An explicit `owner/repo` list                                                       |
| `include_groups` | []string | source     | The union of other groups. May nest; cycles are an error                            |
| `include`        | []string | filter     | Glob allowlist on the repository name. Empty means everything                       |
| `exclude`        | []string | filter     | Glob denylist on the repository name, applied after `include`                       |
| `skip_archived`  | bool     | filter     | Default `true`. Archived repositories reject writes, so filtering beats discovering |
| `skip_forks`     | bool     | filter     | Default `true`                                                                      |
| `visibility`     | string   | filter     | `all` \| `public` \| `private`. Default `all`                                       |
| `topics`         | []string | filter     | GitHub topics a repository must carry — **all** of them                             |
| `exclude_topics` | []string | filter     | Drops a repository carrying **any** of these topics                                 |

- `include` and `exclude` are globs over the **repository name only**, never `owner/repo`, and
  match case-insensitively — GitHub's names do too. `exclude` runs after `include`.
- `topics` keeps a repository only when it carries every listed topic. For *any* of several topics,
  write one group per topic and combine them with `include_groups`:

  ```yaml
  groups:
    php-images:            # docker AND php
      org: specsnl
      topics: [docker, php]
    docker:
      org: specsnl
      topics: [docker]
    php:
      org: specsnl
      topics: [php]
    docker-or-php:         # docker OR php
      include_groups: [docker, php]
  ```

  Topics are matched ignoring case and are written as GitHub shows them: lowercase letters, digits,
  and hyphens. Selecting by topic costs nothing extra — the listing that enumerates an org already
  carries every repository's topics.
- `exclude_topics` drops a repository carrying any one of its topics, after `topics` has had its
  say — every `docker` repository except the ones tagged `deprecated`:

  ```yaml
  groups:
    images:
      org: specsnl
      topics: [docker]
      exclude_topics: [deprecated]
  ```

- A group using `include_groups` may set filters too. They narrow every group it includes — the
  composite selects what its groups select *and* what its own filters allow:

  ```yaml
  groups:
    docker:
      include_groups: [specs-all, personal]
      topics: [docker]       # every docker repository in either group
  ```

  Filters only ever narrow. `include` has to match at every level that sets one, `exclude` and the
  topic lists add up, `skip_archived: true` and `skip_forks: true` apply to every included group,
  and `visibility` has to agree. A composite cannot widen what an included group filtered out: a
  `skip_forks: false` on the composite leaves an included group's `skip_forks: true` as it is.
- The seven filter fields apply to `org`, `user`, and `include_groups` groups. A `repos` entry names a repository
  outright and is never filtered out from under you, so a `repos` group that sets any filter is an
  error — even one written as its default, like `skip_archived: true`. List only the repositories
  you want instead.
- `include_groups` is a union, and it may nest. Two groups including each other is an error, and
  the message prints the whole chain — `a -> b -> c -> a`.
- `user` sees private repositories **only for the account the token belongs to**. Asking for
  `visibility: private` for anybody else selects nothing, and says so on stderr rather than
  quietly doing nothing.

The rule the whole tool rests on: a repository gets every label whose `groups` contain a group that
selects it — and **if no group selects a repository, `labelsync` never touches it**.

[`labelsync groups`]({{< ref "./commands.md#labelsync-groups" >}}) prints what each group actually resolves to,
and on stderr why each filtered repository was dropped. Run it whenever a selector is doing
something you did not expect.

## `defaults`

```yaml
defaults:
  groups: [specs-all]
```

A label with no `groups:` of its own gets these. It is the difference between repeating the same
`groups: [specs-all]` on forty labels and writing it once — nothing more. A label that names its
own groups ignores `defaults` entirely rather than adding to it.

## `renames`

```yaml
renames:
  - from: "bug"
    to: "type: bug"
```

A rename moves an existing label onto a configured name **without losing anything**: it becomes a
`PATCH` carrying `new_name`, so the label keeps its id and every issue and pull request that
carried it still carries it. A delete plus a create would look identical in the label list and
would strip the label from all of them.

Both halves are needed. The `renames:` entry says which existing label to move; a `labels:` entry
for the new name is what it is moved onto — a rename whose `to:` no label declares is rejected,
because it would land on nothing.

Three rules decide whether a rename happens, and all three compare names **case-insensitively**,
because GitHub's label identity does:

| The repository has         | What happens                                                              |
|----------------------------|---------------------------------------------------------------------------|
| `bug`, and no `type: bug`  | The rename is applied                                                     |
| No `bug`                   | Skipped silently — already migrated, or never had it                      |
| Both `bug` and `type: bug` | Skipped — the target is taken. `type: bug` converges; `bug` is left alone |

Because a rename whose `from` no longer exists is skipped silently, an entry can be left in the
file indefinitely: it is a migration that has already happened, and it is also what migrates the
repository you add to the group next month. The worked end-to-end recipe is in
[Commands § Renaming labels]({{< ref "./commands.md#renames" >}}).

That is why labelsync's own
[`labels.yml`](https://github.com/specsnl/labelsync/blob/main/labels.yml) carries `bug` →
`type: bug` and `enhancement` → `type: feature`: GitHub creates those two in every new repository,
and both entries are already inert here — the targets exist — while being the thing that migrates the
next repository instead of unlabelling its issues.

A case-only rename such as `bug` → `Bug` is **rejected**, and needs no entry: casing drift is
converged anyway, by the same mechanism and with the same associations kept.

## What is tidied up as the file is read

A few things are accepted in more than one spelling and mean the same thing, so `export`, edit,
`export` shows your edits and nothing else:

| You write                       | It means                                                   |
|---------------------------------|------------------------------------------------------------|
| `color: "#D73A4A"`              | `d73a4a` — a leading `#` is optional, case does not matter |
| `name: "  type: bug  "`         | `type: bug` — surrounding whitespace is trimmed            |
| A label with no `groups`        | The groups listed under `defaults.groups`                  |
| A group with no `skip_archived` | `skip_archived: true`                                      |
| A group with no `skip_forks`    | `skip_forks: true`                                         |
| A group with no `visibility`    | `visibility: all`                                          |

Names are trimmed before any validation, so `"  bug  "` and `"bug"` are the same name, and a name
that only fits within 50 characters once trimmed is fine.

## What makes a file invalid

The whole file is checked as it is read, **before any request is sent**, and the run stops at the
first problem with the rule it broke. Apart from the first, every rule here is one GitHub enforces
anyway; checking locally is what turns a `422` halfway through a run into a message naming the line
to fix. The first is labelsync's own: a key it does not know is an error rather than something to
skip, because a misspelt filter would quietly widen a group.

| The file says                                                          | Why it is rejected                                                                                                                       |
|------------------------------------------------------------------------|------------------------------------------------------------------------------------------------------------------------------------------|
| `topic: docker`, `skip_archive: true`                                  | A key labelsync does not know, at any level — a misspelt key would otherwise be ignored. The message suggests the key you probably meant |
| No `version`, or a `version` other than `1`                            | The schema version has to be named, not guessed                                                                                          |
| No labels                                                              | There is nothing to reconcile                                                                                                            |
| `bug` and `Bug`                                                        | GitHub cannot hold both — names are case-insensitively unique                                                                            |
| Two labels with the same colour                                        | Colours are unique across the whole file, not per repository                                                                             |
| `color: abc`, `color: "#gggggg"`                                       | A colour is 6 hex digits, with or without a leading `#`                                                                                  |
| A name longer than **50 characters**                                   | GitHub's own bound                                                                                                                       |
| A description longer than **100 characters**                           | GitHub's own bound                                                                                                                       |
| `name: "🐛"`                                                           | A name may contain emoji, but never be only emoji — `🐛 bug` is fine                                                                     |
| A `groups:` entry naming a group that is not defined                   | Almost always a typo                                                                                                                     |
| A group setting both `org:` and `repos:`, or neither                   | A group has exactly one source                                                                                                           |
| `repos:` together with `exclude:`, `skip_forks:`, or another filter    | A named repository is never filtered, so the filter would do nothing                                                                     |
| `topics: ["docker image"]`, `topics: [-php]`                           | GitHub could not hold such a topic, so the group would select nothing                                                                    |
| `topics: [docker]` with `exclude_topics: [docker]`                     | The group could never select anything                                                                                                    |
| A composite with `topics:` including a `repos:` group                  | A named repository is never filtered, however it is reached                                                                              |
| `visibility: public` on a composite over a `visibility: private` group | Together they select nothing                                                                                                             |
| `include_groups` that comes back round to itself                       | The group cannot be resolved to a set of repositories                                                                                    |
| `repos: [labelsync]`, `repos: ["specs nl/x"]`                          | Repositories are written `owner/repo`, in GitHub's own characters                                                                        |
| A rename `to:` a name no label declares                                | The rename would land on nothing                                                                                                         |
| A rename whose `from:` is a label the file declares                    | Including a case-only rename such as `bug` → `Bug`, which is unnecessary — casing is converged anyway                                    |

`labelsync init` writes a file that satisfies every one of these, which is the quickest way to see
what a valid one looks like. The scaffold goes through the same rules as part of the test suite, so
it can never hand you a file the next command rejects.

Under `--output=json`, each of these carries a stable `error_kind` — `duplicate_label_name`,
`invalid_color`, `cyclic_group`, and so on. The full list is in
[Error Handling]({{< ref "../architecture/error-handling.md" >}}).
