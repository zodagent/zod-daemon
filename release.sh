#!/bin/sh
# Publish a release: one command, no prompts.   usage: ./release.sh 0.8.3
# Tests, builds all systems, signs checksums.txt with ~/.zod/daemon-signing.key (build.sh), pushes main, creates the GitHub release with every file and release-notes.md,
# marks it latest, then updates the daemon on this computer once GitHub serves it. Run it from a clean, committed tree. Edit release-notes.md first.
set -eu
cd "$(dirname "$0")"
version="${1:?usage: ./release.sh <version, for example 0.8.3>}"
tag="v$version"
[ -z "$(git status --porcelain)" ] || { echo "release: commit everything first" >&2; exit 1; }
if gh release view "$tag" --repo zodagent/zod-daemon >/dev/null 2>&1; then echo "release: $tag already exists" >&2; exit 1; fi
./build.sh "$version"
[ -f dist/checksums.txt.sig ] || { echo "release: dist/checksums.txt.sig is missing: a release without it cannot be installed by self-update" >&2; exit 1; }
git push origin HEAD:main
echo "uploading about 40 MB; this takes up to a minute and prints nothing until it is done"
gh release create "$tag" dist/* --repo zodagent/zod-daemon --target main --title "Zod Daemon $version (early)" --notes-file release-notes.md --latest
echo "published $tag"
if command -v zod-daemon >/dev/null 2>&1; then
  echo "waiting for GitHub to serve it, then updating this computer's daemon"
  for _ in 1 2 3 4 5 6 7 8 9 10 11 12; do
    zod-daemon update --check 2>/dev/null | grep -q "is out" && break
    sleep 5
  done
  zod-daemon update || true
fi
