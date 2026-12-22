# Zod Daemon

A small background program (one 7 MB binary, no runtime, written in Go) that gives Zod, and any [MCP](https://modelcontextprotocol.io) client, tools on your computer. Today it serves the **browser tools** through the [Zod Browser extension](https://github.com/zodagent/zod-browser-extension) (tabs, pages, forms, bookmarks, history, downloads, logged in as you). It has a command line, a local control API and an MCP endpoint, and it can start at login.

**Status: early (0.1.0, pre-release).** Tested on Linux, including against the real Chrome extension. The macOS and Windows builds compile and are published, but nobody has run them yet; see [Not done yet](#not-done-yet).

## Install

Linux and macOS:

```bash
curl -fsSL https://github.com/zodagent/zod-daemon/releases/latest/download/install.sh | sh
```

Windows (PowerShell):

```powershell
irm https://github.com/zodagent/zod-daemon/releases/latest/download/install.ps1 | iex
```

The script downloads the binary for your computer, checks its SHA-256 against `checksums.txt`, installs it (`~/.local/bin`, or `%LOCALAPPDATA%\zod-daemon` on Windows), sets it to start at login and starts it. Then install the [browser extension](https://github.com/zodagent/zod-browser-extension/releases/latest): it finds the daemon by itself within seconds.

You can also download a binary from the [releases](https://github.com/zodagent/zod-daemon/releases) page and run `zod-daemon start`.

## Control it

```text
zod-daemon start | stop | restart     run it in the background
zod-daemon status [--json]            running? port? is Chrome connected? paused?
zod-daemon pause | resume             switch the tools off/on; the daemon keeps running
zod-daemon logs [-f] [-n N]           the log
zod-daemon autostart on|off|status    start at login
zod-daemon pair                       one-time code to pair a web page (the Zod PWA)
zod-daemon origin add|remove|list     which web pages may call the control API
zod-daemon token                      the admin token, for scripts and MCP clients
zod-daemon tools                      the tools it offers
zod-daemon mcp                        MCP over stdio (starts the daemon if needed)
```

## Use it from an MCP client

Over stdio (Claude Code, Cursor, Claude Desktop):

```bash
claude mcp add --scope user zod-daemon -- zod-daemon mcp
```

Over HTTP: `POST http://127.0.0.1:<port>/mcp` with `Authorization: Bearer <zod-daemon token>` and one JSON-RPC message per request. The port is in `zod-daemon status`.

## How it is safe

- Listens on `127.0.0.1` only.
- The control API and `/mcp` need the admin token (a 0600 file in the daemon's folder, never served over HTTP).
- A web page may call it only if you allowed its address (`zod-daemon origin add https://...`) and then paired it with a one-time code. Any other page gets 403, even with the token.
- The extension pairs with a token that changes every run and only hands out to the extension.
- `pause` stops every tool call and tells the extension to stand down; `stop` ends the process.

## Build from source

```bash
./build.sh 0.1.0     # Go only; builds all five systems from Linux into dist/
go test ./...
```

## Not done yet

- **Routines and background tasks.** The plan is for the daemon to download a JavaScript runtime (Bun) once and run routines as child processes that use the daemon's tools. Not built.
- **Files, shell and other tools** beyond the browser. Not built.
- **macOS and Windows:** built, not run. Autostart uses a LaunchAgent (macOS) and the per-user Run key (Windows) in each system's documented format, untested. The binaries are unsigned: expect a Gatekeeper or SmartScreen warning.
- **Signed releases.** Downloads are checked against `checksums.txt` from the same release, which guards against a bad download, not against a compromised release.

## License

MIT.
