#!/usr/bin/env bash
# Reports upstream flagd commits and releases that main does not contain yet (#400). It reads upstream's public
# repository and posts only to this repository: one tracking issue, opened or updated while upstream is ahead and closed
# once everything is merged. It never merges; the merge-up stays a pull request (CLAUDE.md).
#
# Run it in a checkout of main with the whole history. Environment: UPSTREAM_URL (default open-feature/flagd), GH_REPO and
# GH_TOKEN for gh, RUN_URL (optional, linked from the issue).
set -euo pipefail

upstream=${UPSTREAM_URL:-https://github.com/open-feature/flagd.git}
title='Upstream flagd has changes that are not merged here'
marker='<!-- upstream-check -->'

git fetch --quiet --no-tags "$upstream" '+main:refs/upstream/main' '+refs/tags/*:refs/upstream-tags/*'

# a release counts as merged when its commit is part of main
releases=""
while read -r ref; do
  git merge-base --is-ancestor "$ref" HEAD && continue
  releases+="- \`${ref#refs/upstream-tags/}\` ($(git rev-parse --short "$ref^{commit}"))"$'\n'
done < <(git for-each-ref --sort=-creatordate --format='%(refname)' refs/upstream-tags | grep -E '/v[0-9]' || true)

# the commits of upstream main that main lacks, newest first; merge commits only join history
commits=""
count=0
while IFS=$'\t' read -r sha subject; do
  flag=""
  if [[ $subject =~ ^fix(\(.*\))?!?: ]]; then flag=" **fix**"
  elif [[ $subject =~ ^perf(\(.*\))?!?: ]]; then flag=" **perf**"
  elif [[ $subject =~ ([Ss]ecurity|CVE-[0-9]|GHSA-) ]]; then flag=" **security**"; fi
  # in a code span, so the issue cannot mention a user (@name) or link this repository's #n; a backtick would end the span
  safe=${subject//\`/"'"}
  commits+="- \`${sha}\` \`${safe}\`${flag}"$'\n'
  count=$((count + 1))
done < <(git log --no-merges --format='%h%x09%s' HEAD..refs/upstream/main)

# the oldest open issue with exactly this title that this job opened (not one a person filed by hand), if any
number=$(gh issue list --state open --author app/github-actions --search "\"$title\" in:title" --json number,title \
  --jq "[.[] | select(.title == \"$title\")] | sort_by(.number) | .[0].number // empty")

if [ -z "$releases" ] && [ "$count" -eq 0 ]; then
  if [ -n "$number" ]; then
    gh issue close "$number" --comment "Everything upstream has is merged here again: ${RUN_URL:-}"
  fi
  exit 0
fi

body="${marker}"$'\n'"Upstream \`open-feature/flagd\` has $count commit(s) and $(printf '%s' "$releases" | grep -c . || true) release tag(s) that \`main\` does not contain. Merge \`upstream/main\` into a branch from \`main\` (CLAUDE.md); this issue closes itself when the check finds nothing left."$'\n'
[ -z "$releases" ] || body+=$'\n'"### Releases not merged"$'\n\n'"$releases"
[ "$count" -eq 0 ] || body+=$'\n'"### Commits not merged ($count)"$'\n\n'"$commits"

# the run link changes every run, so it is kept out of the comparison below
body_with_run=$body
[ -z "${RUN_URL:-}" ] || body_with_run+=$'\n'"Checked by ${RUN_URL}"$'\n'
if [ -z "$number" ]; then
  gh issue create --title "$title" --body "$body_with_run"
elif [ "$(gh issue view "$number" --json body --jq .body | tr -d '\r' | grep -v '^Checked by ')" != "${body%$'\n'}" ]; then
  gh issue edit "$number" --body "$body_with_run"
fi
