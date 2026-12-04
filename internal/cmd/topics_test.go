package cmd_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/specsnl/labelsync/internal/util/exit"
)

// topicsConfig selects by topic: every specsnl repository carrying both docker
// and php.
const topicsConfig = `
version: 1

groups:
  php-images:
    org: specsnl
    topics: [docker, php]

defaults:
  groups: [php-images]

labels:
  - name: "type: bug"
    color: "d73a4a"
    description: "Something isn't working"
`

func topicRepoJSON(name string, topics ...string) string {
	quoted := make([]string, 0, len(topics))
	for _, topic := range topics {
		quoted = append(quoted, fmt.Sprintf("%q", topic))
	}

	return fmt.Sprintf(`{"name":%q,"owner":{"login":"specsnl"},"has_issues":true,"topics":[%s]}`,
		name, strings.Join(quoted, ","))
}

// topicsAPI answers the org listing, a single-repository read for each of the
// two repositories, and every label listing with nothing.
func topicsAPI() http.Handler {
	repos := map[string]string{
		"php-8.4": topicRepoJSON("php-8.4", "docker", "php"),
		"node-22": topicRepoJSON("node-22", "docker", "node"),
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path

		switch {
		case strings.HasPrefix(path, "/orgs/specsnl/repos"):
			writeJSON(w, "["+repos["php-8.4"]+","+repos["node-22"]+"]")
		case strings.HasSuffix(path, "/labels"):
			writeJSON(w, `[]`)
		case strings.HasPrefix(path, "/repos/specsnl/") && repos[strings.TrimPrefix(path, "/repos/specsnl/")] != "":
			writeJSON(w, repos[strings.TrimPrefix(path, "/repos/specsnl/")])
		default:
			w.WriteHeader(http.StatusNotFound)
			writeJSON(w, `{"message":"Not Found"}`)
		}
	})
}

func TestGroups_SelectsByTopic(t *testing.T) {
	app, flags := fakeGitHub(t, topicsAPI())
	config := writeConfig(t, topicsConfig)

	_, stdout, stderr, err := runApp(t, app, nil, args(config, flags, "groups")...)
	if err != nil {
		t.Fatalf("groups: %v", err)
	}

	for _, want := range []string{"org: specsnl · topics: docker, php", "specsnl/php-8.4"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout does not contain %q:\n%s", want, stdout)
		}
	}

	if strings.Contains(stdout, "node-22") {
		t.Errorf("stdout lists node-22, which lacks the php topic:\n%s", stdout)
	}

	if !strings.Contains(stderr, "specsnl/node-22") || !strings.Contains(stderr, "missing topic: php") {
		t.Errorf("stderr = %q, want node-22 explained as missing topic: php", stderr)
	}
}

// A --repo target is not enumerated, so the run reads it once to learn its
// topics — and judges it by them exactly as enumeration would have.
func TestSync_RepoFlagIsJudgedByTopics(t *testing.T) {
	for _, tc := range []struct {
		repo     string
		selected bool
	}{
		{"specsnl/php-8.4", true},
		{"specsnl/node-22", false},
	} {
		t.Run(tc.repo, func(t *testing.T) {
			handler, log := watch(topicsAPI())

			app, flags := fakeGitHub(t, handler)
			config := writeConfig(t, topicsConfig)

			_, stdout, stderr, err := runApp(t, app, nil, args(config, flags, "sync", "--dry-run", "--repo", tc.repo)...)
			// Drift is the expected outcome for a selected repository: the
			// fake holds none of the configured labels.
			if err != nil && exit.Of(err) != exit.Drift {
				t.Fatalf("sync: %v", err)
			}

			requests := log.all()

			if len(requests) == 0 || !strings.HasSuffix(requests[0], "/repos/"+tc.repo) {
				t.Fatalf("requests = %v, want the repository read first", requests)
			}

			for _, request := range requests {
				if strings.Contains(request, "/orgs/") {
					t.Errorf("--repo enumerated the org: %v", requests)
				}
			}

			readLabels := false

			for _, request := range requests {
				readLabels = readLabels || strings.HasSuffix(request, "/labels")
			}

			if readLabels != tc.selected {
				t.Errorf("labels read = %t, want %t (requests %v)", readLabels, tc.selected, requests)
			}

			if tc.selected && !strings.Contains(stdout, tc.repo) {
				t.Errorf("stdout = %q, want %s planned", stdout, tc.repo)
			}

			if !tc.selected && !strings.Contains(stderr, "no configured label selects "+tc.repo) {
				t.Errorf("stderr = %q, want %s reported as not selected", stderr, tc.repo)
			}
		})
	}
}

// pushDownConfig composes one org two ways, each narrowed by its own topic,
// and labels each composite differently.
const pushDownConfig = `
version: 1

groups:
  org:
    org: specsnl
  php-images:
    include_groups: [org]
    topics: [php]
  node-images:
    include_groups: [org]
    topics: [node]

labels:
  - name: "lang: php"
    color: "4f5d95"
    description: "PHP"
    groups: [php-images]
  - name: "lang: node"
    color: "339933"
    description: "Node"
    groups: [node-images]
`

func TestGroups_PushesFiltersDown(t *testing.T) {
	handler, log := watch(topicsAPI())

	app, flags := fakeGitHub(t, handler)
	config := writeConfig(t, pushDownConfig)

	_, stdout, stderr, err := runApp(t, app, nil, args(config, flags, "--output", "json", "groups")...)
	if err != nil {
		t.Fatalf("groups: %v", err)
	}

	want := map[string]string{
		"org":         "specsnl/node-22,specsnl/php-8.4",
		"php-images":  "specsnl/php-8.4",
		"node-images": "specsnl/node-22",
	}

	for _, row := range jsonLines(t, stdout) {
		name, _ := row["group"].(string)

		var repos []string
		for _, repo := range row["repos"].([]any) {
			repos = append(repos, repo.(string))
		}

		if got := strings.Join(repos, ","); got != want[name] {
			t.Errorf("group %s selects %s, want %s", name, got, want[name])
		}
	}

	if !strings.Contains(stderr, `php-images\": specsnl/node-22 filtered out — missing topic: php`) {
		t.Errorf("stderr = %q, want node-22 explained under php-images", stderr)
	}

	listings := 0

	for _, request := range log.all() {
		if strings.Contains(request, "/orgs/specsnl/repos") {
			listings++
		}
	}

	if listings != 1 {
		t.Errorf("the org was listed %d times, want once for all three groups", listings)
	}
}

// Two composites narrowing one leaf differently, requested together: each
// repository is synced with the labels of the composite that selects it.
func TestSync_PushedDownFiltersShareOneListing(t *testing.T) {
	handler, log := watch(topicsAPI())

	app, flags := fakeGitHub(t, handler)
	config := writeConfig(t, pushDownConfig)

	_, stdout, _, err := runApp(t, app, nil, args(config, flags, "--output", "json", "sync", "--dry-run",
		"--group", "php-images", "--group", "node-images")...)
	if err != nil && exit.Of(err) != exit.Drift {
		t.Fatalf("sync: %v", err)
	}

	planned := make(map[string][]string)

	for _, row := range jsonLines(t, stdout) {
		repo, _ := row["repo"].(string)
		label, _ := row["name"].(string)

		if repo != "" && label != "" {
			planned[repo] = append(planned[repo], label)
		}
	}

	if got := strings.Join(planned["specsnl/php-8.4"], ","); got != "lang: php" {
		t.Errorf("php-8.4 planned %q, want lang: php only", got)
	}

	if got := strings.Join(planned["specsnl/node-22"], ","); got != "lang: node" {
		t.Errorf("node-22 planned %q, want lang: node only", got)
	}

	listings := 0

	for _, request := range log.all() {
		if strings.Contains(request, "/orgs/specsnl/repos") {
			listings++
		}
	}

	if listings != 1 {
		t.Errorf("the org was listed %d times, want once", listings)
	}
}
