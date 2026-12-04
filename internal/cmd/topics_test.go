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
