package integration_test

import (
	"os"
	"strings"
)

// enabledTagsEnv lists, comma separated, the scenarios that testbed-suites.sh switches on for both images: each tag
// loses its exclusion in the tag expression of the suites. Unset, the suites run as upstream b23f82ec runs them.
const enabledTagsEnv = "TESTBED_ENABLE_TAGS"

// withEnabledTags removes the exclusion of every tag in enabled from the tag expression.
func withEnabledTags(expression, enabled string) string {
	for _, tag := range strings.Split(enabled, ",") {
		if tag = strings.TrimSpace(tag); tag != "" {
			expression = strings.ReplaceAll(expression, " && ~"+tag, "")
		}
	}
	return expression
}

// suiteTags is the tag expression a suite runs with, after the tags the environment switches on.
func suiteTags(expression string) string {
	return withDisabledTags(withEnabledTags(expression, os.Getenv(enabledTagsEnv)), os.Getenv(disabledTagsEnv))
}

// disabledTagsEnv lists, comma separated, the scenarios that testbed-suites.sh switches off for both images, on top of the
// tags the expression excludes. The suites compare the relay testbed with the launchpad image; a scenario the launchpad's
// flagd cannot pass yet has to be left out of both runs for the two pass sets to be comparable.
const disabledTagsEnv = "TESTBED_DISABLE_TAGS"

// withDisabledTags adds the exclusion of every tag in disabled that the expression does not exclude yet.
func withDisabledTags(expression, disabled string) string {
	for _, tag := range strings.Split(disabled, ",") {
		if tag = strings.TrimSpace(tag); tag != "" && !strings.Contains(expression+" ", " && ~"+tag+" ") && !strings.HasSuffix(expression, " && ~"+tag) {
			expression += " && ~" + tag
		}
	}
	return expression
}
