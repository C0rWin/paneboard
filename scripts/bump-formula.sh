#!/usr/bin/env bash
# Point Formula/paneboard.rb in the tap at the source tarball of a tag.
# usage: GH_TOKEN=<tap token> scripts/bump-formula.sh v1.2.3
set -euo pipefail

tag=${1:?usage: bump-formula.sh <tag>}
repo=${GITHUB_REPOSITORY:-C0rWin/paneboard}
tap=${TAP_REPOSITORY:-C0rWin/homebrew-tap}
path=Formula/paneboard.rb
url="https://github.com/$repo/archive/refs/tags/$tag.tar.gz"

sha=$(curl -fsSL "$url" | sha256sum | cut -d' ' -f1)
cur=$(gh api "repos/$tap/contents/$path")
old=$(jq -r .content <<<"$cur" | base64 -d)
new=$(sed -E \
    -e "s|^  url \".*\"$|  url \"$url\"|" \
    -e "s|^  sha256 \".*\"$|  sha256 \"$sha\"|" <<<"$old")

if [[ "$new" == "$old" ]]; then
    echo "formula already at $tag"
    exit 0
fi
grep -q "$sha" <<<"$new" || {
    echo "url/sha256 lines not found" >&2; exit 1
}

gh api -X PUT "repos/$tap/contents/$path" \
    -f message="paneboard ${tag#v}" \
    -f content="$(base64 <<<"$new" | tr -d '\n')" \
    -f sha="$(jq -r .sha <<<"$cur")" >/dev/null
echo "formula bumped to $tag ($sha)"
