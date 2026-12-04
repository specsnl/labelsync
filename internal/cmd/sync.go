package cmd

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/specsnl/labelsync/internal/apply"
	"github.com/specsnl/labelsync/internal/config"
	"github.com/specsnl/labelsync/internal/github"
	"github.com/specsnl/labelsync/internal/labelsync"
	"github.com/specsnl/labelsync/internal/plan"
	"github.com/specsnl/labelsync/internal/util/exit"
)

// The flags sync adds to the persistent set.
const (
	flagDryRun = "dry-run"
	flagMode   = "mode"
	flagYes    = "yes"
	flagRepo   = "repo"
)

// pruneNeedsATerminalHelp is what the non-interactive guard says. It has to name
// both ways out, because the run that hits it is almost always a pipeline that
// wanted one of them and got neither.
const pruneNeedsATerminalHelp = "--mode=prune asks which labels to remove, and stdin is not a terminal — " +
	"pass --yes to remove every candidate, or --dry-run to only list them"

func newSyncCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Reconcile labels against the config",
		Long: `Make every selected repository match the config, or with --dry-run, print what
that would take and write nothing.

  labelsync sync                                # apply, every group
  labelsync sync --dry-run                      # print the plan, write nothing
  labelsync sync --group websites               # only these groups, repeatable
  labelsync sync --repo specsnl/labelsync       # only these repositories
  labelsync sync --mode prune                   # also ask what to remove
  labelsync sync --mode prune --yes             # remove every unconfigured label

Applying is append mode by default: missing labels are created, existing ones
are updated, and unconfigured labels sitting on a configured colour are
recoloured. Nothing is ever deleted.

"--mode=prune" additionally lists every unconfigured label as a removal
candidate, and then asks which of them to delete. Deleting a label removes it
from every issue and pull request that carries it, and nothing restores that, so
prune is never implicit: it needs the mode, and removal needs either an answer
to the prompt or "--yes". Without a terminal on stdin and without "--yes" the
run refuses rather than prompting a pipe that cannot answer. "--dry-run" only
lists, and needs neither.

Exit codes follow terraform plan -detailed-exitcode, and the outcome codes are
bits that combine:

  0  in sync, or applied cleanly   4  some repositories could not be reached
  1  the run failed                6  both of the above
  2  --dry-run found pending changes

Run "labelsync export <owner/repo>" first, before the first sync against
repositories that already have labels. Descriptions are authoritative: a label
whose description the config does not carry has its description cleared, and
export is what captures the ones you already have.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			opts, err := syncOptions(app, cmd)
			if err != nil {
				return err
			}

			return runSync(cmd.Context(), app, opts)
		},
	}

	flags := cmd.Flags()
	flags.Bool(flagDryRun, false, "Compute and print the plan, writing nothing")
	flags.String(flagMode, string(plan.ModeAppend), `Reconciliation mode: "append" or "prune"`)
	flags.BoolP(flagYes, "y", false, "With --mode=prune, remove every unconfigured label without prompting")
	flags.StringArray(flagGroup, nil, "Only sync this group (repeatable)")
	flags.StringArray(flagRepo, nil, "Only sync this owner/repo, bypassing group enumeration (repeatable)")

	return cmd
}

// syncOpts is what the command's own flags resolved to.
type syncOpts struct {
	dryRun bool
	mode   plan.Mode
	groups []string
	repos  []string

	// assumeYes is --yes: take every removal candidate without asking.
	assumeYes bool
}

// syncOptions reads and validates the command's flags, before anything is
// loaded or any request is sent.
//
// # The non-interactive guard
//
// A prune that has to ask which labels to remove, and has nobody to ask, fails
// here — before the config is read and before the first request. Failing late
// would be worse than failing: a pipeline would spend its enumeration and its
// label reads and then block on a prompt it cannot see, until somebody cancels
// the job. That is the most common way an interactive CLI breaks in CI, and the
// reason ErrInteractiveRequired exists.
//
// The question is asked of **stdin**, because the hang it prevents is a read with
// nobody to answer it. A job with a terminal on stderr and its stdin closed must
// still refuse to prompt, so checking the stream the prompt draws on would be
// checking the wrong one.
//
// --dry-run is exempt, and deliberately: a dry run lists the candidates and
// removes none of them, so it never prompts and there is nothing to guard. Firing
// the guard there would take away the one prune a pull-request check can run.
func syncOptions(app *App, cmd *cobra.Command) (syncOpts, error) {
	flags := cmd.Flags()

	opts := syncOpts{}
	opts.dryRun, _ = flags.GetBool(flagDryRun)
	opts.groups, _ = flags.GetStringArray(flagGroup)
	opts.repos, _ = flags.GetStringArray(flagRepo)

	mode, _ := flags.GetString(flagMode)

	switch plan.Mode(mode) {
	case plan.ModeAppend, plan.ModePrune:
		opts.mode = plan.Mode(mode)
	default:
		return opts, fmt.Errorf("invalid --%s %q: want %q or %q", flagMode, mode, plan.ModeAppend, plan.ModePrune)
	}

	opts.assumeYes, _ = flags.GetBool(flagYes)

	// Append mode never prompts and never deletes, so --yes has nothing to
	// answer. It is refused rather than ignored: append is also what a user gets
	// when they meant to prune and forgot the mode, and accepting --yes there
	// would turn that slip into a clean run that deleted nothing and said so
	// nowhere. The flag no longer carries the word "prune" to jog the memory,
	// which makes the slip likelier rather than less.
	if opts.assumeYes && opts.mode != plan.ModePrune {
		return opts, fmt.Errorf("--%s needs --%s=%s: append mode never deletes",
			flagYes, flagMode, plan.ModePrune)
	}

	if opts.mode == plan.ModePrune && !opts.dryRun && !opts.assumeYes && !app.canPrompt() {
		return opts, fmt.Errorf("%w: %s", labelsync.ErrInteractiveRequired, pruneNeedsATerminalHelp)
	}

	return opts, nil
}

// runSync is the whole pipeline: config, client, groups, enumeration, label
// reads, plan, render — and then, unless --dry-run said otherwise, the writes.
func runSync(ctx context.Context, app *App, opts syncOpts) error {
	cfg, err := config.Load(app.ConfigPath)
	if err != nil {
		return err
	}

	client, err := app.client(ctx)
	if err != nil {
		return err
	}

	// Free — GET /rate_limit does not itself count against the limit — and worth
	// the round trip for two reasons: somebody is reading the diagnostics, or the
	// run is about to write and the budget decides whether it can finish. It also
	// seeds the limiter, so the first request of the run is as informed as the
	// last.
	if app.Debug || !opts.dryRun {
		if _, err := client.RateLimit(ctx); err != nil {
			slog.Debug("could not read the rate limit at startup", "error", err)
		}
	}

	resolution, err := app.resolve(ctx, client, cfg)
	if err != nil {
		return err
	}

	repos, err := targets(ctx, app, client, resolution, opts)
	if err != nil {
		return err
	}

	desired, repos := coveredRepos(app, resolution, repos, len(opts.repos) > 0)

	read, err := client.ReadLabels(ctx, repos, app.Concurrency)
	if err != nil {
		return err
	}

	p := plan.Plan{Repos: make([]plan.RepoPlan, 0, len(read))}

	for _, entry := range read {
		p.Repos = append(p.Repos, plan.Compute(
			entry.Repo,
			desired[entry.Repo.String()],
			currentLabels(entry.Labels),
			opts.mode,
			cfg.Renames,
		))
	}

	// The plan is the product either way, and it goes out before anything is
	// written: a user watching a long apply should be able to see what it is
	// about to do, and the stdout of an apply then matches the stdout of the dry
	// run that preceded it.
	//
	// Under prune it is also the removal report the selection is made against.
	// Every candidate is on stdout, with its repository and the reason it is one,
	// before the prompt asks about any of them and before anything is deleted.
	plan.Render(app.Out, p)

	if !opts.dryRun {
		// The selection narrows the plan before the budget check, so a run is
		// costed against the deletes that were accepted rather than the ones that
		// were offered.
		writing, err := selectRemovals(ctx, app, opts, p)
		if err != nil {
			return err
		}

		if err := applyPlan(ctx, app, client, writing, opts.mode); err != nil {
			return err
		}
	}

	client.Failures().Report(app.Out)

	return outcome(p, client.Failures(), opts.dryRun)
}

// applyPlan does the writing half, once the plan is on stdout.
//
// The budget check is here rather than in internal/apply because it is a policy
// question — is a half-finished apply worse than none at all — and the answer is
// yes for this command. The limiter knows the budget and deliberately only
// answers; refusing is the caller's call.
func applyPlan(ctx context.Context, app *App, client *github.Client, p plan.Plan, mode plan.Mode) error {
	writes := apply.Writes(p)

	if !client.Affordable(writes) {
		remaining, reset, _ := client.RemainingBudget()

		return fmt.Errorf("%w: %s to make, %s left until the budget resets at %s",
			labelsync.ErrBudgetExhausted,
			plural(writes, "write"),
			plural(remaining, "request"),
			reset.UTC().Format(time.RFC3339),
		)
	}

	// So a wait renders "resuming in 04:32 · 143 writes remaining" rather than
	// only the delay. Sitting out four minutes is a different proposition when
	// what is left is three writes and when it is three hundred.
	client.ExpectWrites(writes)

	report, err := apply.Apply(ctx, client, p, mode, apply.WithProgress(app.progress()))

	// The report is written even when the run ended early, because it is the only
	// account of what was already changed. A failed apply that says nothing about
	// what it did leaves a user with no way to find out but to look.
	app.Out.WriteResult(report, "applied: %d created · %d updated · %d deleted · %d unchanged",
		report.Created, report.Updated, report.Deleted, report.Unchanged)

	return err
}

// targets resolves which repositories the run is about: the ones --repo named,
// or the ones the requested groups enumerate.
//
// --repo bypasses **enumeration**, not the config: a repository named on the
// command line still only gets the labels the groups that select it ask for, and
// gets nothing at all when no group does. Bypassing that too would make --repo
// the one way to touch a repository the config does not cover, which is the
// safety property the whole tool rests on.
func targets(
	ctx context.Context,
	app *App,
	client *github.Client,
	resolution *config.Resolution,
	opts syncOpts,
) ([]config.Repo, error) {
	if len(opts.repos) > 0 {
		return namedTargets(ctx, app, client, resolution, opts.repos)
	}

	names, err := requestedGroups(resolution, opts.groups)
	if err != nil {
		return nil, err
	}

	var selectors []config.Selector

	for _, name := range names {
		selectors = append(selectors, resolution.SelectorsFor(name)...)
	}

	// Each leaf is listed once, however many of the requested groups reach it,
	// and then every requested selector judges that listing — a composed group
	// may have narrowed the leaf, and only the selectors know how.
	selections, err := client.Select(ctx, resolution.Leaves(selectors), app.Concurrency)
	if err != nil {
		return nil, err
	}

	return github.Union(github.Narrow(selections, selectors)), nil
}

// namedTargets parses the --repo values and looks up the ones a selector cannot
// judge by name alone.
//
// A repository named on the command line was never enumerated, so it carries
// no metadata. Judged as it is, it would pass skip_archived and skip_forks, and
// never match a topics group. One GET each puts back what enumeration would
// have known — but only for a repository some org or user selector for its
// owner actually filters on, so a --repo covered by repos: groups alone, or by
// none, still costs nothing.
func namedTargets(
	ctx context.Context,
	app *App,
	client *github.Client,
	resolution *config.Resolution,
	raw []string,
) ([]config.Repo, error) {
	named := make([]config.Repo, 0, len(raw))

	var lookup []config.Repo

	for _, ref := range raw {
		repo, err := config.ParseRepoRef(ref)
		if err != nil {
			return nil, fmt.Errorf("--%s: %w", flagRepo, err)
		}

		named = append(named, repo)

		if resolution.NeedsLookup(repo) {
			lookup = append(lookup, repo)
		}
	}

	if len(lookup) == 0 {
		return named, nil
	}

	found, err := client.LookupRepos(ctx, lookup, app.Concurrency)
	if err != nil {
		return nil, err
	}

	looked := make(map[string]config.Repo, len(found))
	for _, repo := range found {
		looked[strings.ToLower(repo.String())] = repo
	}

	// In the order they were named. A repository that needed a lookup and did
	// not get one could not be read, is already in the failure summary, and is
	// left out rather than judged on facts nobody has.
	out := make([]config.Repo, 0, len(named))

	for _, repo := range named {
		if !resolution.NeedsLookup(repo) {
			out = append(out, repo)

			continue
		}

		if got, ok := looked[strings.ToLower(repo.String())]; ok {
			out = append(out, got)
		}
	}

	return out, nil
}

// coveredRepos drops the repositories no configured label selects, and returns
// the desired label set of each one that survived, keyed by owner/repo.
//
// Dropping them is the resolution rule applied one step earlier than the
// planner's own guard: a repository the config does not cover is never touched,
// so reading its labels would be a request spent on a repository nothing will be
// done to. The guard in plan.Compute stays where it is — this is an
// optimisation, not the safety property.
//
// explicit says the repositories were named with --repo. That changes only how
// loudly an uncovered one is reported: naming a repository and being told
// nothing at all about it is the case worth a warning, whereas an enumerated
// group full of repositories no label targets is ordinary and belongs in --debug.
func coveredRepos(
	app *App,
	resolution *config.Resolution,
	repos []config.Repo,
	explicit bool,
) (map[string][]config.Label, []config.Repo) {
	desired := make(map[string][]config.Label, len(repos))
	covered := make([]config.Repo, 0, len(repos))

	for _, repo := range repos {
		labels := resolution.Desired(repo)
		if len(labels) == 0 {
			if explicit {
				app.Out.Warn("no configured label selects %s — it will not be touched", repo)
			} else {
				slog.Debug("no configured label selects this repository", "repo", repo.String())
			}

			continue
		}

		desired[repo.String()] = labels

		covered = append(covered, repo)
	}

	return desired, covered
}

// currentLabels converts the client's labels into the planner's.
//
// The two types are declared to be the same shape for exactly this, so bridging
// them is a conversion rather than a mapping function — and the compiler notices
// if either side drifts. See the note at the top of internal/github/labels.go.
func currentLabels(labels []github.Label) []plan.Label {
	out := make([]plan.Label, len(labels))
	for i, label := range labels {
		out[i] = plan.Label(label)
	}

	return out
}

// outcome turns what the run found into the code it exits with.
//
// The bits are OR-ed rather than ranked, so a dry run that both drifted and could
// not reach a repository exits 6. A non-zero code that is not a failure travels
// on a carrier with no wrapped error, so main prints nothing: the drift *was* the
// successful result, and the diff is already on stdout.
func outcome(p plan.Plan, failures *github.Failures, dryRun bool) error {
	code := exit.OK

	if dryRun && drifted(p) {
		code |= exit.Drift
	}

	code |= failures.ExitCode()

	if code == exit.OK {
		return nil
	}

	return &exit.Err{Code: code}
}

// drifted reports whether the plan holds anything that would change a
// repository. A no-op is a label that was checked and already matched, which is
// the opposite of drift.
func drifted(p plan.Plan) bool {
	summary := plan.Summarise(p)

	return summary.Created+summary.Updated+summary.Deleted > 0
}
