package evaluatortestkit

import (
	"errors"
	"fmt"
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

// tagToken is one tag of an expression, with its "~"; a tag runs to the next space, operator or parenthesis (@os.linux).
var tagToken = regexp.MustCompile(`~?@[^\s&|,()~]+`)

// featureLineTags returns the tags of a feature file line: a line whose first non-blank character is "@" holds
// whitespace-separated tags up to a "#" comment.
func featureLineTags(line string) []string {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "@") {
		return nil
	}
	var tags []string
	for _, f := range strings.Fields(line) {
		if strings.HasPrefix(f, "#") {
			break
		}
		if strings.HasPrefix(f, "@") {
			tags = append(tags, f)
		}
	}
	return tags
}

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
			for _, tag := range featureLineTags(line) {
				tags[tag] = true
			}
		}
		return nil
	})
	if err != nil || features == 0 {
		t.Fatalf("no feature files under %s (git submodule update --init test-harness): %v", root, err)
	}
	return tags
}

// goTags returns the tags in the string constants of a Go file whose name pick accepts. A picked constant that is not a
// single string literal (a concatenation, a derivation from another constant) fails, because the guard could not read its
// tags; so does a file in which fewer than min constants were picked.
func goTags(t *testing.T, file string, min int, pick func(name string) bool) []tagSource {
	t.Helper()
	out, err := readGoTags(file, min, pick)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// readGoTags is goTags with its failures returned, so that a test can check which one.
func readGoTags(file string, min int, pick func(name string) bool) ([]tagSource, error) {
	f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
	if err != nil {
		return nil, err
	}
	var out []tagSource
	var problems []string
	picked := 0
	ast.Inspect(f, func(n ast.Node) bool {
		spec, ok := n.(*ast.ValueSpec)
		if !ok {
			return true
		}
		for i, name := range spec.Names {
			if !pick(name.Name) {
				continue
			}
			picked++
			var lit *ast.BasicLit
			if i < len(spec.Values) {
				lit, _ = spec.Values[i].(*ast.BasicLit)
			}
			if lit == nil || lit.Kind != token.STRING {
				problems = append(problems, fmt.Sprintf("%s: %s is not a single string literal: keep it one, or extend the guard to read it", file, name.Name))
				continue
			}
			v, _ := strconv.Unquote(lit.Value)
			for _, tok := range tagToken.FindAllString(v, -1) {
				out = append(out, tagSource{tok, file + ": " + name.Name})
			}
		}
		return true
	})
	if picked < min {
		problems = append(problems, fmt.Sprintf("%s: found %d tag constants, want at least %d: the guard no longer sees them", file, picked, min))
	}
	if len(problems) > 0 {
		return nil, errors.New(strings.Join(problems, "\n"))
	}
	return out, nil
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
	if len(out) == 0 {
		t.Fatalf("%s: array %s holds no tag", file, name)
	}
	return out
}

// makefileTags returns the tags a recipe or variable line of the Makefile sets in TESTBED_ENABLE_TAGS or
// TESTBED_DISABLE_TAGS; comments are prose and are not read.
func makefileTags(t *testing.T, file string) []tagSource {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var out []tagSource
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		for _, m := range makefileEnvTags.FindAllStringSubmatch(line, -1) {
			for _, tok := range tagToken.FindAllString(m[1], -1) {
				out = append(out, tagSource{tok, file + ": " + strings.TrimSpace(line)})
			}
		}
	}
	return out
}

var makefileEnvTags = regexp.MustCompile(`TESTBED_(?:ENABLE|DISABLE)_TAGS\s*[:?]?=\s*(\S*)`)

func repoPath(parts ...string) string {
	return filepath.Join(append([]string{"..", ".."}, parts...)...)
}

// collectTags gathers the tags of every tag expression of the repository, without a leading "~": an exclusion needs its
// tag to exist as much as an inclusion does.
func collectTags(t *testing.T) []tagSource {
	t.Helper()
	var all []tagSource
	all = append(all, goTags(t, repoPath("test", "integration", "integration_test.go"), 3,
		func(n string) bool { return strings.HasSuffix(n, "Tags") })...)
	all = append(all, goTags(t, repoPath("test", "integration", "scenario_floor_test.go"), 2,
		func(n string) bool { return n == "enabled" || n == "disabled" })...)
	script := repoPath(".github", "scripts", "testbed-suites.sh")
	all = append(all, shellArrayTags(t, script, "enabled_tags")...)
	all = append(all, shellArrayTags(t, script, "disabled_tags")...)
	all = append(all, makefileTags(t, repoPath("Makefile"))...)
	for i := range all {
		all[i].tag = strings.TrimPrefix(all[i].tag, "~")
	}
	return all
}

// testkitTags are the tags test/evaluator-testkit selects within the evaluator suite alone.
func testkitTags() []tagSource {
	var out []tagSource
	for _, e := range excludedTags {
		out = append(out, tagSource{e.tag, "test/evaluator-testkit/testkit.go: excludedTags"})
	}
	return append(out, tagSource{jsonlogicTag, "test/evaluator-testkit/testkit.go: jsonlogicTag"})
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
	// The testkit selects within the evaluator suite only, so a tag that only another suite still carries does not count.
	suiteHave := harnessTags(t, filepath.Join(suiteDir, "gherkin"))
	for _, m := range missingTags(testkitTags(), suiteHave) {
		t.Errorf("tag %s occurs in no feature file of the evaluator suite: renamed or removed upstream, or misspelled", m)
	}
}

func TestMissingTagsAreReported(t *testing.T) {
	got := missingTags([]tagSource{{"@rpc", "a"}, {"@rcp", "b"}, {"@os", "c"}}, map[string]bool{"@rpc": true, "@os.linux": true})
	if len(got) != 2 || !strings.HasPrefix(got[0], "@os ") || !strings.HasPrefix(got[1], "@rcp") {
		t.Fatalf("got %v", got)
	}
}

func TestTagParsing(t *testing.T) {
	if got := featureLineTags("    @unixsocket @os.linux"); strings.Join(got, ",") != "@unixsocket,@os.linux" {
		t.Errorf("tag line: %v", got)
	}
	if got := featureLineTags("  @caching @a # note @b"); strings.Join(got, ",") != "@caching,@a" {
		t.Errorf("tag line with a comment: %v", got)
	}
	if got := featureLineTags("  # @caching"); got != nil {
		t.Errorf("comment line: %v", got)
	}
	if got := featureLineTags("  Given a flag"); got != nil {
		t.Errorf("step line: %v", got)
	}
	got := tagToken.FindAllString("@rpc && ~@os.linux && (~@a||@b),@c", -1)
	if strings.Join(got, " ") != "@rpc ~@os.linux ~@a @b @c" {
		t.Errorf("expression: %v", got)
	}
}

func TestGoTagsRejectsADerivedConstant(t *testing.T) {
	file := filepath.Join(t.TempDir(), "x.go")
	src := "package x\nconst base = \"@rpc\"\nconst rpcTags = base + \" && ~@cachng\"\n"
	if err := os.WriteFile(file, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	// The error must be the derived constant's, not the minimum's: a name that picked nothing fails the minimum too.
	_, err := readGoTags(file, 1, func(n string) bool { return n == "rpcTags" })
	if err == nil || !strings.Contains(err.Error(), "rpcTags is not a single string literal") || strings.Contains(err.Error(), "want at least") {
		t.Fatalf("a derived constant did not fail the guard as such: %v", err)
	}
	// A name that matches nothing fails on the minimum alone.
	_, err = readGoTags(file, 1, func(n string) bool { return n == "nothing" })
	if err == nil || !strings.Contains(err.Error(), "want at least") {
		t.Fatalf("a missing constant did not fail the minimum: %v", err)
	}
	// A plain literal is read.
	got, err := readGoTags(file, 1, func(n string) bool { return n == "base" })
	if err != nil || len(got) != 1 || got[0].tag != "@rpc" {
		t.Fatalf("got %v, %v", got, err)
	}
}
