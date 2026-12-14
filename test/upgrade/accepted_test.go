package upgrade

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// issueItems returns the items of testdata/issue-78.txt.
func issueItems(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile("testdata/issue-78.txt")
	require.NoError(t, err)
	return Issue78Items(string(data))
}

// check returns what is wrong with the entries against the items of the issue: the list is empty when each item of #78
// has exactly one entry, each entry of kind #78 names an item, every entry says how it is shown or pinned, and a known
// break names its owner.
func check(a *Accepted, items []string) []string {
	var problems []string
	matched := make([]int, len(items))
	for _, e := range a.Entries {
		switch e.Kind {
		case KindIssue78:
			found := false
			marker := ChangeMarker(e.Change)
			if marker == "" {
				problems = append(problems, "the entry has no valid change (correctness-fix, security-fix or deliberate-deviation): "+e.Item)
			}
			for i, item := range items {
				if strings.Contains(item, e.Item) {
					matched[i]++
					found = true
					if marker != "" && !strings.HasPrefix(item, marker+" ") {
						problems = append(problems, "the item of #78 does not start with "+marker+": "+e.Item)
					}
				}
			}
			if !found {
				problems = append(problems, "the entry names no item of #78: "+e.Item)
			}
			for _, o := range e.Observations {
				if _, ok := scenarios[o.Scenario]; !ok {
					problems = append(problems, "the observation names no scenario: "+o.Scenario+"/"+o.Key)
				}
				if o.Key == "" || strings.Contains(o.Key, "*") || strings.Contains(o.Scenario, "*") {
					problems = append(problems, "the observation is a wildcard: "+o.Scenario+"/"+o.Key)
				}
				if o.Baseline == o.Candidate {
					problems = append(problems, "the observation accepts no difference: "+o.Scenario+"/"+o.Key)
				}
			}
			if len(e.Observations) == 0 && len(e.CoveredBy) == 0 {
				problems = append(problems, "the entry is neither shown by a scenario nor pinned by a test: "+e.Item)
			}
		case KindUnreleasedUpstream:
			if e.Upstream == "" {
				problems = append(problems, "the unreleased upstream change names no commit: "+e.Item)
			}
			if len(e.Observations) == 0 {
				problems = append(problems, "the unreleased upstream change shows no observation: "+e.Item)
			}
			for _, o := range e.Observations {
				if o.Scenario != ScenarioSpans && scenarios[o.Scenario] == nil {
					problems = append(problems, "the observation names no scenario: "+o.Scenario+"/"+o.Key)
				}
				if o.Key == "" || strings.Contains(o.Key, "*") || o.Baseline == o.Candidate {
					problems = append(problems, "the observation is a wildcard or accepts no difference: "+o.Scenario+"/"+o.Key)
				}
			}
		case KindKnownBreak:
			if e.Owner == "" {
				problems = append(problems, "the known break has no owner: "+e.Item)
			}
		default:
			problems = append(problems, "unknown kind "+e.Kind+": "+e.Item)
		}
	}
	for i, item := range items {
		if matched[i] != 1 {
			problems = append(problems, "the item of #78 has "+string(rune('0'+matched[i]))+" entries: "+item)
		}
	}
	return problems
}

// TestAcceptedMatchesIssue pins that accepted.yaml and issue 78 list the same items: an item without an entry, or an
// entry without an item, fails.
func TestAcceptedMatchesIssue(t *testing.T) {
	a, err := LoadAccepted("accepted.yaml")
	require.NoError(t, err)
	items := issueItems(t)
	require.Len(t, items, 39, "the items of #78")
	require.Empty(t, check(a, items))

	t.Run("an entry without an item fails", func(t *testing.T) {
		orphan := &Accepted{Entries: append(append([]Entry{}, a.Entries...),
			Entry{Kind: KindIssue78, Item: "A change nobody approved", CoveredBy: []string{"nothing"}})}
		require.Contains(t, strings.Join(check(orphan, items), "\n"), "names no item of #78: A change nobody approved")
	})
	t.Run("an item without an entry fails", func(t *testing.T) {
		fewer := &Accepted{Entries: a.Entries[1:]}
		require.Contains(t, strings.Join(check(fewer, items), "\n"), "has 0 entries: **Deliberate deviation.** A failed first fetch")
	})
	t.Run("an observation that is a wildcard, or names no scenario, fails", func(t *testing.T) {
		wild := &Accepted{Entries: append(append([]Entry{}, a.Entries...), Entry{Kind: KindIssue78, Item: "A failed first fetch", Observations: []AcceptedDifference{
			{Scenario: "sigterm", Key: "*", Baseline: "a", Candidate: "b"},
			{Scenario: "nowhere", Key: "exit-code", Baseline: "a", Candidate: "b"},
		}})}
		problems := strings.Join(check(wild, items), "\n")
		require.Contains(t, problems, "the observation is a wildcard: sigterm/*")
		require.Contains(t, problems, "the observation names no scenario: nowhere/exit-code")
	})
	t.Run("a difference with other values is not accepted", func(t *testing.T) {
		_, ok := a.Allows(Difference{"unreachable-source", "exit-code", "1", "2"})
		require.False(t, ok)
		_, ok = a.Allows(Difference{"unreachable-source", "exit-code", "1", "<not observed>"})
		require.True(t, ok)
		require.NotEmpty(t, a.Unfired(), "the other observations did not fire")
	})
	t.Run("an entry without a change fails", func(t *testing.T) {
		bare := append([]Entry{}, a.Entries...)
		bare[0].Change = ""
		require.Contains(t, strings.Join(check(&Accepted{Entries: bare}, items), "\n"), "the entry has no valid change")
	})
	t.Run("an item that starts with another label fails", func(t *testing.T) {
		other := append([]Entry{}, a.Entries...)
		other[0].Change = ChangeSecurity
		require.Contains(t, strings.Join(check(&Accepted{Entries: other}, items), "\n"), "the item of #78 does not start with **Security fix.**")
	})
	t.Run("a known break without an owner fails", func(t *testing.T) {
		ownerless := &Accepted{Entries: append(append([]Entry{}, a.Entries...), Entry{Kind: KindKnownBreak, Item: "go get"})}
		require.Contains(t, strings.Join(check(ownerless, items), "\n"), "has no owner")
	})
}

// TestSurfaces pins that every surface of UC-009 is either run by a scenario that exists or covered by named tests.
func TestSurfaces(t *testing.T) {
	data, err := os.ReadFile("surfaces.yaml")
	require.NoError(t, err)
	var list struct {
		Surfaces []struct {
			Surface   string   `yaml:"surface"`
			Scenario  string   `yaml:"scenario"`
			CoveredBy []string `yaml:"covered_by"`
		} `yaml:"surfaces"`
	}
	require.NoError(t, yaml.Unmarshal(data, &list))
	require.NotEmpty(t, list.Surfaces)
	for _, s := range list.Surfaces {
		if s.Scenario != "" {
			require.Contains(t, scenarios, s.Scenario, s.Surface)
			continue
		}
		require.NotEmpty(t, s.CoveredBy, "the surface is neither run nor covered: "+s.Surface)
	}
}

// TestGuideCoversAcceptedItems pins that the migration guide has a section for every item of #78 that accepted.yaml
// allows, under the item's own words, and names each known break. CI runs it with `make test`, which a change to
// docs/ alone does not trigger: it guards changes to accepted.yaml and to #78.
func TestGuideCoversAcceptedItems(t *testing.T) {
	data, err := os.ReadFile("../../docs/guides/upgrade-to-flagd-full.md")
	require.NoError(t, err)
	guide := strings.ReplaceAll(string(data), "\r\n", "\n")
	a, err := LoadAccepted("accepted.yaml")
	require.NoError(t, err)
	for _, e := range a.Entries {
		switch e.Kind {
		case KindIssue78:
			require.Contains(t, guide, "\n#### "+e.Item+"\n\n"+ChangeMarker(e.Change)+" ", "the guide has no section for #78's item that starts with its change")
		case KindKnownBreak, KindUnreleasedUpstream:
			require.NotEmpty(t, e.Guide, "the known break names no text of the guide: "+e.Item)
			require.Contains(t, guide, e.Guide, "the guide does not name the known break: "+e.Item)
		}
	}
}

// TestUnreleasedUpstreamNeedsItsCommit pins that an upstream-unreleased entry without a commit, or with a span
// observation that accepts nothing, fails the check.
func TestUnreleasedUpstreamNeedsItsCommit(t *testing.T) {
	bad := &Accepted{Entries: []Entry{{Kind: KindUnreleasedUpstream, Item: "x",
		Observations: []AcceptedDifference{{Scenario: ScenarioSpans, Key: "k", Baseline: "a", Candidate: "a"}}}}}
	problems := strings.Join(check(bad, nil), "\n")
	require.Contains(t, problems, "names no commit")
	require.Contains(t, problems, "accepts no difference")
}

func TestSpanDifferences(t *testing.T) {
	line := func(attrs string) string {
		return "scope | POST / | SPAN_KIND_SERVER | STATUS_CODE_UNSET | parent=<root> | " + attrs
	}
	same := []string{line("a=1"), "scope | other | K | S | parent=<root> | "}
	require.Empty(t, spanDifferences(same, same))
	got := spanDifferences(append([]string{line("a=1")}, same[1]), append([]string{line("a=1,f=2")}, same[1]))
	require.Equal(t, []Difference{{ScenarioSpans, "scope | POST / | SPAN_KIND_SERVER | STATUS_CODE_UNSET | parent=<root>", "a=1", "a=1,f=2"}}, got)
	got = spanDifferences(same, same[:1])
	require.Equal(t, "<not observed>", got[0].Candidate)
}
