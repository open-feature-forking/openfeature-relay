package workflows

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// upstream-check.sh (#400) against real git repositories (an "upstream" and a clone of it that plays main) and a fake gh
// that keeps one issue in a directory.

const fakeGH = `#!/usr/bin/env bash
state=$GH_STATE
echo "gh $*" >> "$state/calls"
case "$1 $2" in
"issue list") if [ -f "$state/open" ]; then cat "$state/open"; fi ;;
"issue view") cat "$state/body" ;;
"issue create") echo 7 > "$state/open"; while [ $# -gt 0 ]; do [ "$1" = --body ] && printf '%s' "$2" > "$state/body"; shift; done ;;
"issue edit") while [ $# -gt 0 ]; do [ "$1" = --body ] && printf '%s' "$2" > "$state/body"; shift; done ;;
"issue close") rm -f "$state/open" ;;
esac
`

type upstreamRig struct {
	t               *testing.T
	up, main, state string
	runs            int
}

func (r *upstreamRig) git(dir string, args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t",
		"GIT_COMMITTER_EMAIL=t@example.com", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func (r *upstreamRig) commit(subject string) {
	r.t.Helper()
	r.git(r.up, "commit", "--allow-empty", "-q", "-m", subject)
}

// check runs the script in main and returns the calls it made to gh.
func (r *upstreamRig) check() string {
	r.t.Helper()
	r.runs++
	cmd := exec.Command("bash", filepath.Join(root(r.t), ".github", "scripts", "upstream-check.sh"))
	cmd.Dir = r.main
	cmd.Env = append(os.Environ(), "UPSTREAM_URL="+r.up, "GH_STATE="+r.state, "PATH="+filepath.Join(r.state, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"),
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null", "RUN_URL=https://example.test/run/"+strconv.Itoa(r.runs))
	if out, err := cmd.CombinedOutput(); err != nil {
		r.t.Fatalf("upstream-check.sh: %v\n%s", err, out)
	}
	calls, _ := os.ReadFile(filepath.Join(r.state, "calls"))
	_ = os.Remove(filepath.Join(r.state, "calls"))
	return string(calls)
}

func (r *upstreamRig) body() string {
	b, _ := os.ReadFile(filepath.Join(r.state, "body"))
	return string(b)
}

func newUpstreamRig(t *testing.T) *upstreamRig {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		skip(t, "needs bash")
	}
	dir := t.TempDir()
	r := &upstreamRig{t: t, up: filepath.Join(dir, "up"), main: filepath.Join(dir, "main"), state: filepath.Join(dir, "state")}
	for _, d := range []string{r.up, filepath.Join(r.state, "bin")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(r.state, "bin", "gh"), []byte(fakeGH), 0o755); err != nil {
		t.Fatal(err)
	}
	r.git(r.up, "init", "-q", "-b", "main")
	r.commit("feat: first")
	r.git(r.up, "tag", "flagd/v1.0.0")
	r.git(dir, "clone", "-q", r.up, r.main)
	return r
}

func TestUpstreamCheckOpensUpdatesAndClosesTheIssue(t *testing.T) {
	r := newUpstreamRig(t)

	if calls := r.check(); strings.Contains(calls, "issue create") || strings.Contains(calls, "issue close") {
		t.Errorf("everything is merged and no issue is open, but gh was called: %s", calls)
	}

	r.commit("fix: a bug")
	r.commit("chore(deps): bump")
	r.git(r.up, "tag", "flagd/v1.1.0")
	r.commit("perf: faster")
	calls := r.check()
	if !strings.Contains(calls, "issue create") {
		t.Fatalf("no issue created: %s", calls)
	}
	body := r.body()
	for _, want := range []string{"### Releases not merged", "`flagd/v1.1.0`", "### Commits not merged (3)", "`fix: a bug` **fix**", "`perf: faster` **perf**", "`chore(deps): bump`\n"} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "flagd/v1.0.0") {
		t.Errorf("a merged release is listed:\n%s", body)
	}
	if strings.Index(body, "Releases not merged") > strings.Index(body, "Commits not merged") {
		t.Errorf("release tags must come before the commits:\n%s", body)
	}

	// unchanged: no second issue, no edit
	if calls := r.check(); strings.Contains(calls, "issue create") || strings.Contains(calls, "issue edit") {
		t.Errorf("an unchanged state must leave the open issue alone: %s", calls)
	}

	// upstream moves on: the open issue is updated, not duplicated
	r.commit("fix(security): CVE-2099-1 in the parser")
	calls = r.check()
	if strings.Contains(calls, "issue create") || !strings.Contains(calls, "issue edit 7") {
		t.Errorf("want an edit of issue 7: %s", calls)
	}
	if !strings.Contains(r.body(), "CVE-2099-1 in the parser` **fix**") || !strings.Contains(r.body(), "Commits not merged (4)") {
		t.Errorf("body not updated:\n%s", r.body())
	}

	// main merges upstream: the issue closes
	r.git(r.main, "-c", "user.name=t", "-c", "user.email=t@example.com", "pull", "-q", "--no-rebase", "--no-edit", "--no-ff", r.up, "main")
	if calls := r.check(); !strings.Contains(calls, "issue close 7") {
		t.Errorf("the issue is not closed once everything is merged: %s", calls)
	}
}

var codeSpan = regexp.MustCompile("`[^`]*`")

func TestUpstreamCheckKeepsSubjectsFromMentioningOrLinking(t *testing.T) {
	r := newUpstreamRig(t)
	r.commit("chore(deps): update @open-feature/flagd-maintainers thanks (#1)")
	r.commit("fix: tick `@evil` # 2 (#2)")
	r.check()
	outside := codeSpan.ReplaceAllString(r.body(), "")
	for _, bad := range []string{"@open-feature", "@evil", "(#1)", "(#2)", "#1", "#2"} {
		if strings.Contains(outside, bad) {
			t.Errorf("%q is outside a code span, so GitHub would mention or link it:\n%s", bad, r.body())
		}
	}
	if !strings.Contains(r.body(), "@open-feature/flagd-maintainers thanks (#1)") {
		t.Errorf("the subject is lost:\n%s", r.body())
	}
}

func TestUpstreamCheckDoesNotEditAnIssueWhenOnlyTheRunLinkChanged(t *testing.T) {
	r := newUpstreamRig(t)
	r.commit("fix: a bug")
	r.check()
	if calls := r.check(); strings.Contains(calls, "issue edit") || strings.Contains(calls, "issue create") {
		t.Errorf("a new run with nothing new upstream edited the issue: %s", calls)
	}
}

func TestUpstreamCheckWorkflowIsWeeklyManualAndOnlyWritesIssues(t *testing.T) {
	text := read(t, ".github", "workflows", "upstream-check.yaml")
	assertIn(t, text, "schedule:\n    - cron:")
	assertIn(t, text, "workflow_dispatch:")
	assertIn(t, text, "permissions:\n  contents: read\n")
	assertIn(t, text, "      issues: write\n")
	assertIn(t, text, "if: github.repository == 'open-feature-forking/openfeature-relay'")
	assertIn(t, text, "fetch-depth: 0")
	assertIn(t, text, ".github/scripts/upstream-check.sh")
	assertCount(t, 1, text, "issues: write")
	assertIn(t, text, "    permissions:\n      contents: read\n      issues: write\n    env:\n")
	assertIn(t, text, "      GH_REPO: ${{ github.repository }}\n")
	assertNotIn(t, text, "open-feature/flagd")
	assertIn(t, text, "concurrency:\n  group: upstream-check\n  cancel-in-progress: false\n")
	assertIn(t, text, "persist-credentials: false")
	// read-only towards upstream and never merges: the script only fetches and talks to issues
	script := read(t, ".github", "scripts", "upstream-check.sh")
	for _, bad := range []string{"git push", "git merge ", "gh pr ", "gh api"} {
		assertNotIn(t, script, bad)
	}
}
