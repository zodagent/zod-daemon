#!/bin/sh
# Publish a release: one command, no prompts.   usage: ./release.sh [patch|minor|major|0.8.3]   (nothing: patch)
# Picks the next version, tests, builds all systems, signs checksums.txt with ~/.zod/daemon-signing.key (build.sh), pushes main, creates the GitHub release with every file and
# release-notes.md, marks it latest, then updates the daemon on this computer once GitHub serves it. Run it from a clean, committed tree. Edit and commit release-notes.md first
# to say it in your own words; when it has not changed since the last release, the notes list the commits. Nothing is pushed until the tests and the builds have passed.
# ./release.sh --check [version]   says whether it could release, and which version, and stops there.
set -eu
cd "$(dirname "$0")"
check=""
[ "${1:-}" = --check ] && { check=1; shift; }
want="${1:-patch}"
stop() { echo "release: $1" >&2; exit 1; }
[ -z "$(git status --porcelain)" ] || stop "commit everything first"
git fetch -q --tags origin main
[ "$(git rev-list --count HEAD..origin/main)" = 0 ] || stop "GitHub has commits you do not: run git pull --rebase first"
last="$(git tag --list 'v[0-9]*' --sort=-v:refname | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' | head -n 1)"
[ -n "$last" ] || stop "no earlier version tag to count from"
if [ "$(git rev-list --count "$last..HEAD")" = 0 ]; then echo "daemon: nothing new since $last"; exit 0; fi
IFS=. read -r major minor patch <<EOF
${last#v}
EOF
case "$want" in
  patch) version="$major.$minor.$((patch + 1))" ;;
  minor) version="$major.$((minor + 1)).0" ;;
  major) version="$((major + 1)).0.0" ;;
  *) version="$want" ;;
esac
echo "$version" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+$' || stop "\"$want\" is not patch, minor, major or a version like 0.8.3"
tag="v$version"
[ "$(printf '%s\n%s\n' "$last" "$tag" | sort -V | tail -n 1)" = "$tag" ] && [ "$tag" != "$last" ] || stop "$tag is not later than $last"
[ -f "${ZOD_DAEMON_SIGNING_KEY:-$HOME/.zod/daemon-signing.key}" ] || stop "no signing key: installed daemons only take a signed release"
command -v go >/dev/null 2>&1 || stop "Go is not installed"
gh auth status >/dev/null 2>&1 || stop "log in to GitHub first: gh auth login"
echo "daemon: ${last#v} -> $version"
git log --reverse --format='  - %s' "$last..HEAD"
[ -z "$check" ] || exit 0

./build.sh "$version"
[ -f dist/checksums.txt.sig ] || stop "dist/checksums.txt.sig is missing: a release without it cannot be installed by self-update"
if git diff --quiet "$last" HEAD -- release-notes.md; then
  git log --reverse --format='- %s' "$last..HEAD" > release-notes.md
fi
sed "s/Status: early ([0-9.]*)/Status: early ($version)/" README.md > dist/README.tmp && cat dist/README.tmp > README.md && rm dist/README.tmp
[ -z "$(git status --porcelain)" ] || git commit -q -m "Release notes for $version" -- release-notes.md README.md
git -c credential.helper= -c 'credential.helper=!gh auth git-credential' push origin HEAD:main # signed in by gh
echo "uploading about 40 MB; this takes up to a minute and prints nothing until it is done"
gh release create "$tag" dist/* --repo zodagent/zod-daemon --target "$(git rev-parse HEAD)" --title "Zod Daemon $version (early)" --notes-file release-notes.md --latest
echo "published $tag"
if command -v zod-daemon >/dev/null 2>&1; then
  echo "waiting for GitHub to serve it, then updating this computer's daemon"
  for _ in 1 2 3 4 5 6 7 8 9 10 11 12; do
    zod-daemon update --check 2>/dev/null | grep -q "is out" && break
    sleep 5
  done
  zod-daemon update || true
fi
