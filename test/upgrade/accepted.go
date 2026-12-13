package upgrade

import (
	"fmt"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// Kinds of entries in accepted.yaml.
const (
	// KindIssue78 names an item of #78, the behaviour changes that were approved before the drop-in rule.
	KindIssue78 = "#78"
	// KindKnownBreak names a difference that is not accepted for good: the use case that removes it owns it.
	KindKnownBreak = "known-break"
	// KindUnreleasedUpstream names a difference from the pinned release that an upstream change explains, which this
	// repository carries and no flagd release does yet. The pin's next bump that releases the change makes its
	// observations unfired, and the entry goes.
	KindUnreleasedUpstream = "upstream-unreleased"
	// ScenarioSpans is the scenario name of the span comparison (TestSpans); its observations are keyed by the identity
	// of the span.
	ScenarioSpans = "spans"
)

// Entry is one difference between the pinned flagd release and the flagd-full the Builder made that the project lead accepts.
type Entry struct {
	Kind string `yaml:"kind"`
	// Item is text that appears in the item of #78 (kind #78) or names the break (kind known-break).
	Item string `yaml:"item"`
	// Upstream names the upstream commit and change that explain an upstream-unreleased entry.
	Upstream string `yaml:"upstream,omitempty"`
	// Owner is the use case that removes a known break.
	Owner string `yaml:"owner,omitempty"`
	// Observations are the differences of the differential that the entry allows, each with the values both flagds are
	// expected to show.
	Observations []AcceptedDifference `yaml:"observations,omitempty"`
	// CoveredBy names the tests that pin an item the black-box differential cannot observe.
	CoveredBy []string `yaml:"covered_by,omitempty"`
	// Guide is text of the migration guide that names a known break.
	Guide string `yaml:"guide,omitempty"`
	Note  string `yaml:"note,omitempty"`
	// Change says why an entry of kind #78 differs from released flagd: one of the Change constants. The issue item and
	// the guide section of the entry start with its label.
	Change string `yaml:"change,omitempty"`
}

// The reasons an entry of kind #78 differs from released flagd.
const (
	// ChangeCorrectness: released flagd's behaviour is a bug or reports something untrue, and the relay does the right thing.
	ChangeCorrectness = "correctness-fix"
	// ChangeSecurity: released flagd's behaviour leaks a secret or leaves a resource unbounded, and the relay closes it.
	ChangeSecurity = "security-fix"
	// ChangeDeviation: released flagd's behaviour is defensible, and the relay chose differently on purpose.
	ChangeDeviation = "deliberate-deviation"
)

// changeLabels are the words the issue item and the guide section of an entry start with, in bold.
var changeLabels = map[string]string{
	ChangeCorrectness: "Correctness fix.",
	ChangeSecurity:    "Security fix.",
	ChangeDeviation:   "Deliberate deviation.",
}

// ChangeMarker is the bold label an entry's item and guide section start with; empty for an unknown change.
func ChangeMarker(change string) string {
	if label, ok := changeLabels[change]; ok {
		return "**" + label + "**"
	}
	return ""
}

// AcceptedDifference is one difference an entry accepts: the observation of a scenario, and what each flagd shows. A
// difference with other values is not accepted. An absent observation is "<not observed>".
type AcceptedDifference struct {
	Scenario  string `yaml:"scenario"`
	Key       string `yaml:"key"`
	Baseline  string `yaml:"baseline"`
	Candidate string `yaml:"candidate"`
}

// Difference is one observation that the two flagds disagree on.
type Difference struct {
	Scenario, Key, Baseline, Candidate string
}

// Accepted is the content of accepted.yaml.
type Accepted struct {
	Entries []Entry `yaml:"accepted"`
	fired   map[AcceptedDifference]bool
}

// LoadAccepted reads accepted.yaml.
func LoadAccepted(path string) (*Accepted, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var a Accepted
	if err := yaml.Unmarshal(data, &a); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &a, nil
}

// Allows returns the entry that accepts the difference, if any. It matches the scenario, the key and both values
// exactly, and notes that the observation fired.
func (a *Accepted) Allows(d Difference) (Entry, bool) {
	got := AcceptedDifference(d)
	for _, e := range a.Entries {
		for _, o := range e.Observations {
			if o == got {
				if a.fired == nil {
					a.fired = map[AcceptedDifference]bool{}
				}
				a.fired[o] = true
				return e, true
			}
		}
	}
	return Entry{}, false
}

// Unfired returns the observations of the differential's scenarios that no difference matched.
func (a *Accepted) Unfired() []AcceptedDifference { return a.unfired(false) }

// UnfiredSpans returns the observations of the span comparison that no difference matched.
func (a *Accepted) UnfiredSpans() []AcceptedDifference { return a.unfired(true) }

func (a *Accepted) unfired(spans bool) []AcceptedDifference {
	var out []AcceptedDifference
	for _, e := range a.Entries {
		for _, o := range e.Observations {
			if (o.Scenario == ScenarioSpans) == spans && !a.fired[o] {
				out = append(out, o)
			}
		}
	}
	return out
}

// Issue78Items returns the items of the issue text: the lines that start with a checkbox.
func Issue78Items(issue string) []string {
	var items []string
	for _, line := range strings.Split(issue, "\n") {
		if strings.HasPrefix(line, "- [ ] ") || strings.HasPrefix(line, "- [x] ") {
			items = append(items, line[len("- [ ] "):])
		}
	}
	return items
}
