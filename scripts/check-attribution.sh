#!/bin/sh
# Only inspect new commit identities. Historical releases retain their original credits.
set -eu
base=${1:?expected base commit}
head=${2:?expected head commit}
identities=$(git log --format='%an <%ae>%n%(trailers:key=Co-authored-by,valueonly,unfold)' "$base..$head")
if printf '%s\n' "$identities" | grep -Ei '^[[:space:]]*cursor(agent)?[[:space:]]*<|<cursoragent@cursor[.]com>' >/dev/null; then
    echo "Remove Cursor author or co-author attribution from new commits." >&2
    exit 1
fi
