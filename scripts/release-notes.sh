#!/usr/bin/env bash
# Print a version's section of CHANGELOG.md, the notes of its GitHub release.
# usage: scripts/release-notes.sh v1.2.3
set -euo pipefail

tag=${1:?usage: release-notes.sh <tag>}
version=${tag#v}
changelog="$(dirname "$0")/../CHANGELOG.md"

notes=$(awk -v head="## $version" '
    $0 == head { on = 1; next }
    on && /^## / { exit }
    on { print }
' "$changelog" | sed '/./,$!d')
if [[ -z $notes ]]; then
    echo "release-notes.sh: no \"## $version\" section in CHANGELOG.md" >&2
    exit 1
fi
printf '%s\n' "$notes"
