#!/bin/sh
# Only inspect new commit identities. Historical releases retain their original credits.
set -eu
base=${1:?expected base commit}
head=${2:?expected head commit}
identities=$(git log --no-show-signature --no-notes --format='%an <%ae>%n%(trailers:key=Co-authored-by,valueonly,unfold)' "$base..$head")
# GitHub may use either a username-only or an ID-prefixed noreply address.
name='^[[:blank:]]*cursor([[:blank:]]*agent)?[[:blank:]]*<'
email='<cursoragent@cursor[.]com>|<([0-9]+[+])?cursoragent@users[.]noreply[.]github[.]com>'
if printf '%s\n' "$identities" | grep -Ei -e "$name" -e "$email" >/dev/null; then
    echo "Remove Cursor author or co-author attribution from new commits." >&2
    exit 1
fi
