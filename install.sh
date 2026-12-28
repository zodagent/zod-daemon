#!/bin/sh
# Install the Zod daemon on Linux or macOS:
#   curl -fsSL https://github.com/zodagent/zod-daemon/releases/latest/download/install.sh | sh
# It downloads the binary for this computer, checks its SHA-256, puts it in ~/.local/bin, starts it at login and starts it now.
# Options (environment): ZOD_DAEMON_VERSION=v0.5.0  ZOD_DAEMON_BIN_DIR=/some/dir  ZOD_DAEMON_BASE_URL=<where the files are>  ZOD_DAEMON_NO_AUTOSTART=1  ZOD_DAEMON_NO_EXTENSION=1  ZOD_DAEMON_NO_OPEN=1  ZOD_DAEMON_NO_CLAUDE=1
set -eu

REPO="zodagent/zod-daemon"
BIN_DIR="${ZOD_DAEMON_BIN_DIR:-$HOME/.local/bin}"

say() { printf '%s\n' "$*"; }
fail() { printf 'zod-daemon install: %s\n' "$*" >&2; exit 1; }

case "$(uname -s)" in
  Linux) os=linux ;;
  Darwin) os=darwin ;;
  *) fail "this script is for Linux and macOS; on Windows use install.ps1" ;;
esac
case "$(uname -m)" in
  x86_64|amd64) arch=amd64 ;;
  aarch64|arm64) arch=arm64 ;;
  *) fail "no build for this processor: $(uname -m)" ;;
esac

if [ -n "${ZOD_DAEMON_BASE_URL:-}" ]; then
  base="$ZOD_DAEMON_BASE_URL"
elif [ -n "${ZOD_DAEMON_VERSION:-}" ]; then
  base="https://github.com/$REPO/releases/download/$ZOD_DAEMON_VERSION"
else
  base="https://github.com/$REPO/releases/latest/download"
fi

file="zod-daemon_${os}_${arch}"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

fetch() { # url, output
  if command -v curl >/dev/null 2>&1; then curl -fsSL "$1" -o "$2"
  elif command -v wget >/dev/null 2>&1; then wget -qO "$2" "$1"
  else fail "curl or wget is needed"; fi
}

say "Downloading $file ..."
fetch "$base/$file" "$tmp/$file" || fail "could not download $base/$file"
fetch "$base/checksums.txt" "$tmp/checksums.txt" || fail "could not download the checksums"

want="$(grep " $file\$" "$tmp/checksums.txt" | awk '{print $1}')"
[ -n "$want" ] || fail "no checksum for $file"
if command -v sha256sum >/dev/null 2>&1; then got="$(sha256sum "$tmp/$file" | awk '{print $1}')"
elif command -v shasum >/dev/null 2>&1; then got="$(shasum -a 256 "$tmp/$file" | awk '{print $1}')"
else fail "sha256sum or shasum is needed to check the download"; fi
[ "$want" = "$got" ] || fail "the download does not match its checksum; nothing was installed"

mkdir -p "$BIN_DIR"
install -m 0755 "$tmp/$file" "$BIN_DIR/zod-daemon"
say "Installed $BIN_DIR/zod-daemon ($("$BIN_DIR/zod-daemon" version))"

if [ -z "${ZOD_DAEMON_NO_AUTOSTART:-}" ]; then
  "$BIN_DIR/zod-daemon" autostart on || say "Could not set start at login; run: zod-daemon autostart on"
fi
"$BIN_DIR/zod-daemon" start

# the Zod web app, already paired with this daemon (ZOD_DAEMON_NO_OPEN=1 skips it)
if [ -z "${ZOD_DAEMON_NO_OPEN:-}" ]; then
  "$BIN_DIR/zod-daemon" open || true
fi

# the Chrome extension: download it, open Chrome at chrome://extensions and put its folder on the clipboard (Chrome keeps the last two clicks for you)
if [ -z "${ZOD_DAEMON_NO_EXTENSION:-}" ]; then
  "$BIN_DIR/zod-daemon" extension install || say "Could not prepare the extension; later: zod-daemon extension install"
fi

case ":$PATH:" in
  *":$BIN_DIR:"*) ;;
  *) say ""; say "Add this to your shell profile so 'zod-daemon' works anywhere:"; say "  export PATH=\"$BIN_DIR:\$PATH\"" ;;
esac
say ""
say "The daemon and its extension copy update themselves (zod-daemon autoupdate off to stop that)."
say "Control the daemon with: zod-daemon status | pause | resume | restart | stop | logs | help"
# Claude Code: register the daemon as its MCP server once, so a new session has the browser, file and shell tools with nothing to type. An entry called
# zod-browser that points somewhere else (an older bridge, a moved folder) is replaced; anything else in Claude Code is left alone. ZOD_DAEMON_NO_CLAUDE=1 skips it.
mcp_cmd="claude mcp add --scope user zod-browser -- $BIN_DIR/zod-daemon mcp"
if [ -z "${ZOD_DAEMON_NO_CLAUDE:-}" ] && command -v claude >/dev/null 2>&1; then
  if claude mcp get zod-browser 2>/dev/null | grep -qF "$BIN_DIR/zod-daemon"; then
    say "Claude Code already uses this daemon (zod-browser)."
  else
    claude mcp remove zod-browser --scope user >/dev/null 2>&1 || true
    if claude mcp add --scope user zod-browser -- "$BIN_DIR/zod-daemon" mcp >/dev/null 2>&1; then
      say "Registered with Claude Code as zod-browser: start a new Claude Code session to use it."
    else
      say "Could not register with Claude Code; run:  $mcp_cmd"
    fi
  fi
else
  say "Use it from Claude Code:  $mcp_cmd"
fi
