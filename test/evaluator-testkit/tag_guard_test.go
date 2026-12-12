package evaluatortestkit

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The suites select scenarios by Gherkin tag. A tag that a testbed bump renames or removes selects nothing, or no longer
// excludes anything, and the scenario floors (minimums with slack) do not notice. This guard reads every place the
// repository defines a tag expression and fails when a tag does not occur in the feature files of the pinned test-harness
// (#346), so the rename fails at the bump. It needs the submodule and no container.

var (
	tagToken = regexp.MustCompile(`~?@[A-Za-z0-9_-]+`)
	// A line of tags in a feature file holds nothing but tags.
	tagLine = regexp.MustCompile(`^\s*(@[A-Za-z0-9_-]+\s*)+$`)
)

// tagSource is a tag and the place of this repository it was read from.
type tagSource struct{ tag, where string }

// harnessTags returns every tag that a feature file of the pinned test-harness carries, from any directory of it.
func harnessTags(t *testing.T, root string) map[string]bool {
	t.Helper()
	tags := map[string]bool{}
	features := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == "node_modules" || d.Name() == ".git") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".feature") {
			return nil
		}
		features++
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, line := range strings.Split(string(raw), "\n") {
			if tagLine.MatchString(line) {
				for _, tok := range strings.Fields(line) {
					tags[tok] = true
				}
			}
		}
		return nil
	})
	if err != nil || features == 0 {
		t.Fatalf("no feature files under %s (git submodule update --init test-harness): %v", root, err)
	}
	return tags
}

// goTags returns the tags in the string constants of a Go file whose name pick accepts.
func goTags(t *testing.T, file string, pick func(name string) bool) []tagSource {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []tagSource
	ast.Inspect(f, func(n ast.Node) bool {
		spec, ok := n.(*ast.ValueSpec)
		if !ok {
			return true
		}
		for i, name := range spec.Names {
			if !pick(name.Name) || i >= len(spec.Values) {
				continue
			}
			lit, ok := spec.Values[i].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				continue
			}
			v, _ := strconv.Unquote(lit.Value)
			for _, tok := range tagToken.FindAllString(v, -1) {
				out = append(out, tagSource{tok, file + ": " + name.Name})
			}
		}
		return true
	})
	return out
}

// shellArrayTags returns the tags in the bash array name=(...) of a script.
func shellArrayTags(t *testing.T, file, name string) []tagSource {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^\s*` + name + `=\(([^)]*)\)`).FindStringSubmatch(string(raw))
	if m == nil {
		t.Fatalf("%s has no array %s: the guard reads it, so update the guard with the script", file, name)
	}
	var out []tagSource
	for _, tok := range tagToken.FindAllString(m[1], -1) {
		out = append(out, tagSource{tok, file + ": " + name})
	}
	return out
}

// makefileTags returns the tags a comment of the Makefile names; recipe lines (@echo, @set) are not read.
func makefileTags(t *testing.T, file string) []tagSource {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var out []tagSource
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(line, "#") {
			continue
		}
		for _, tok := range tagToken.FindAllString(line, -1) {
			out = append(out, tagSource{tok, file + ": comment"})
		}
	}
	return out
}

func repoPath(parts ...string) string {
	return filepath.Join(append([]string{"..", ".."}, parts...)...)
}

// collectTags gathers the tags of every tag expression of the repository, without a leading "~": an exclusion needs its
// tag to exist as much as an inclusion does.
func collectTags(t *testing.T) []tagSource {
	t.Helper()
	var all []tagSource
	all = append(all, goTags(t, repoPath("test", "integration", "integration_test.go"),
		func(n string) bool { return strings.HasSuffix(n, "Tags") })...)
	all = append(all, goTags(t, repoPath("test", "integration", "scenario_floor_test.go"),
		func(n string) bool { return n == "enabled" || n == "disabled" })...)
	script := repoPath(".github", "scripts", "testbed-suites.sh")
	all = append(all, shellArrayTags(t, script, "enabled_tags")...)
	all = append(all, shellArrayTags(t, script, "disabled_tags")...)
	all = append(all, makefileTags(t, repoPath("Makefile"))...)
	for _, e := range excludedTags {
		all = append(all, tagSource{e.tag, "test/evaluator-testkit/testkit.go: excludedTags"})
	}
	all = append(all, tagSource{jsonlogicTag, "test/evaluator-testkit/testkit.go: jsonlogicTag"})
	for i := range all {
		all[i].tag = strings.TrimPrefix(all[i].tag, "~")
	}
	return all
}

// missingTags lists the tags that no feature carries, with the place each was read from.
func missingTags(sources []tagSource, have map[string]bool) []string {
	var out []string
	for _, s := range sources {
		if !have[s.tag] {
			out = append(out, s.tag+" ("+s.where+")")
		}
	}
	sort.Strings(out)
	return out
}

func TestEveryTagOfTheSuiteExpressionsExistsInThePinnedTestbed(t *testing.T) {
	have := harnessTags(t, repoPath("test-harness"))
	sources := collectTags(t)
	if len(sources) < 20 {
		t.Fatalf("read only %d tags from the tag expressions; a source moved and the guard no longer sees it", len(sources))
	}
	for _, m := range missingTags(sources, have) {
		t.Errorf("tag %s occurs in no feature file of the pinned test-harness: renamed or removed upstream, or misspelled", m)
	}
}

func TestMissingTagsAreReported(t *testing.T) {
	got := missingTags([]tagSource{{"@rpc", "a"}, {"@rcp", "b"}}, map[string]bool{"@rpc": true})
	if len(got) != 1 || !strings.HasPrefix(got[0], "@rcp") {
		t.Fatalf("got %v", got)
	}
}
