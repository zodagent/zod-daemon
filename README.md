# Zod Daemon

A small background program (one 7 MB binary, no runtime, written in Go) that gives Zod, and any [MCP](https://modelcontextprotocol.io) client, tools on your computer. It serves the **browser tools** through the [Zod Browser extension](https://github.com/zodagent/zod-browser-extension) (tabs, pages, forms, bookmarks, history, downloads, logged in as you), **file and shell tools** for the whole computer, and **scheduled JavaScript routines**. It has a command line, a local control API and an MCP endpoint, and it can start at login.

**Status: early (0.1.0).** Tested on Linux, including against the real Chrome extension. The macOS and Windows builds compile and are published, but nobody has run them yet; see [Not done yet](#not-done-yet).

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
zod-daemon update [--check]           check for a newer daemon and install it (signed releases only)
zod-daemon autoupdate [on|off]        whether it updates itself
zod-daemon extension install|update|status|path|open   the Chrome extension, kept current
zod-daemon pair                       one-time code to pair a web page (the Zod PWA)
zod-daemon origin add|remove|list     which web pages may call the control API
zod-daemon token                      the admin token, for scripts and MCP clients
zod-daemon runtime install|use|status|remove   the JavaScript runtime (Bun) for routines
zod-daemon task add|list|run|logs|enable|disable|remove   routines on a schedule
zod-daemon model status [--json]|install|remove|auto [on|off]   the blind controller's model pack (kept and checked, never acted on)
zod-daemon access [files|shell on|off]  the file and shell tools: show or switch
zod-daemon tools                      the tools it offers
zod-daemon status --check             exits 1 when it is not running (container health checks)
zod-daemon mcp                        MCP over stdio (starts the daemon if needed)
```

## Use it from an MCP client

Over stdio (Claude Code, Cursor, Claude Desktop):

```bash
claude mcp add --scope user zod-daemon -- zod-daemon mcp
```

Over HTTP: `POST http://127.0.0.1:<port>/mcp` with `Authorization: Bearer <zod-daemon token>` and one JSON-RPC message per request. The port is in `zod-daemon status`.

## The Zod web app

The [web app](https://zodagent.github.io/zod-pwa/) runs entirely in your browser. Pair it with the daemon and its chat can use your Chrome, your files and a terminal (each change asks first, as Settings says), and routines run on schedule even when the page is closed.

```bash
zod-daemon open      # opens the web app, already paired with this daemon (--print shows the link)
zod-daemon pair      # a one-time code and the same link
```

- The link carries a one-time code (after the `#`, which no server ever sees); the app trades it for access and keeps that in this browser. The daemon allows only the web app's own address by default (`zod-daemon origin add <address>` for another), and a page still needs the code.
- Chrome asks once to let a web page reach "other apps and services on this device". That is the page talking to this daemon on 127.0.0.1.
- Routines are written in the app (a file with `// when — what` and one function). The daemon runs them with Bun on the app's own schedules (by hand, once, every N minutes, on days at a time, monthly), as `zod.<group>.<name>(args)` calls of its tools, for example `zod.browser.tabs()`. The task API the app uses: `POST /api/daemon/tasks/save|set|remove|run`, `GET /api/daemon/tasks/log`.

## Updates, and the Chrome extension

**The daemon updates itself.** A few minutes after it starts, and every six hours, it looks for a newer release. It installs one only if the release's `checksums.txt` carries a valid **ed25519 signature** from the owner's key (the public key is built into the program), the binary matches its signed checksum, and no routine or background command is running. Then it restarts into the new version. A bad signature, a changed file or an unsigned release changes nothing.

```bash
zod-daemon update            # check and install now (--check only looks)
zod-daemon autoupdate off    # stop self-updating (on|off; ZOD_DAEMON_AUTOUPDATE overrides)
```

Self-update is **on** for a daemon on your computer and **off** in a container or beyond localhost, where a new image is the way to update. The first signed release is 0.5.0 (its update to 0.5.1 was the first real one), so older ones update by running the installer again. The installers check the SHA-256 only; the signature is checked by the daemon's own updates.

**The extension.** Chrome does not let any program switch an unpacked extension on for you (Developer mode and *Load unpacked* are yours), so the daemon does everything else:

```bash
zod-daemon extension install   # downloads it, opens chrome://extensions, copies the folder path
zod-daemon extension status    # installed version, and whether a newer one is out
```

Do the two clicks once (Developer mode, then Load unpacked on the folder it names). After that the daemon keeps that folder current when a new extension release is out, and tells the running extension, which reloads itself from the folder. The installers run `extension install` for you (`ZOD_DAEMON_NO_EXTENSION=1` skips it).

## Files and terminal

Besides the browser tools, the daemon gives any MCP client (and your routines) full access to this computer's files and a command shell, on Linux, macOS and Windows:

| Tool | What it does |
|---|---|
| `fs_list`, `fs_stat` | list a folder (up to 6 levels deep), check a file |
| `fs_read`, `fs_write` | read and write files: text or base64, windows of large files, append |
| `fs_mkdir`, `fs_move`, `fs_delete` | make, move and delete (it refuses to delete a filesystem root or your home folder) |
| `shell_run` | run a command and wait: `sh -c` on Linux and macOS, PowerShell on Windows (or `cmd`, `bash`, ...), with cwd, environment and a timeout |
| `shell_start`, `shell_read`, `shell_write`, `shell_stop`, `shell_list` | run something long in the background, read its output, send it input, stop it and everything it started |

`~` is your home folder and a relative path is relative to it. There is **no pseudo-terminal**: programs that need a real TTY (editors, `sudo` asking for a password) do not work; run them non-interactively.

**These tools can change or delete anything you can, so they are a switch you control.** On a daemon that only listens on this computer they are **on**; once the daemon listens beyond this computer (Docker, a server) they are **off** until you turn them on, and the daemon logs a warning when they are on there.

```bash
zod-daemon access                  # shows files and shell: on/off
zod-daemon access shell off        # takes effect at once, no restart
zod-daemon access files on
# or by environment (wins over the file): ZOD_DAEMON_FILES=1  ZOD_DAEMON_SHELL=0
```

`zod-daemon pause` switches every tool off, these included. Every call also needs the admin token.

## Routines: JavaScript tasks on a schedule

The daemon can run your own JavaScript on a schedule, even when no browser or app is open, with the daemon's tools at hand. It runs them with [Bun](https://bun.sh), which it downloads once (checked against the SHA-256 list Bun publishes with the release):

```bash
zod-daemon runtime install                                   # one time, about 30 MB
zod-daemon task add tabs ./tabs.js --every 30m               # or: --daily 09:30   [--timeout 5m]
zod-daemon task run tabs                                     # run it now and see the output
zod-daemon task list | logs <name> | enable <name> | disable <name> | remove <name>
```
## Web tools

`web_fetch {url, maxChars}` reads a page as plain text and `web_search {query, limit}` looks something up (DuckDuckGo's plain page, no key). Both refuse addresses on this computer or its network, checked when the connection is made.

## Connectors: other MCP servers, through this daemon

The daemon can start other MCP servers (stdio) and offer their tools next to its own, named `<id>__<tool>`. The Zod web app's Connectors screen lists a few well-known ones (they need Node's `npx` on the computer) and can start your own command. Starting one runs a command here, so it needs shell access (`zod-daemon access shell on`) and only the admin API can do it, never an agent calling tools. The ones that were on start again with the daemon; the list is `connectors.json` in the data folder.

```
POST /api/daemon/connectors                       the running ones and the catalog
POST /api/daemon/connectors/connect   {"id":"memory"}   or {"id":"mine","command":"npx","args":["-y","some-mcp"],"env":{}}
POST /api/daemon/connectors/disconnect | remove   {"id":"memory"}
```


A routine is a `.js`, `.mjs` or `.ts` file. The helper `zod-daemon` is importable by name, and calls the same tools an MCP client has:

```js
import { tool, tools, log } from 'zod-daemon'
const tabs = await tool('browser_tabs')
log('open tabs:', tabs.length)
```

- Each routine runs in its own process, in its own folder (`tasks/<name>`), with `ZOD_DAEMON_URL`, `ZOD_DAEMON_TOKEN` and `ZOD_TASK` set. It is stopped at its timeout (default 5 minutes), with everything it started.
- A task that is already running is not started twice, and at most 4 run at once.
- While the daemon is **paused** no routine starts; due routines run when you resume. A routine missed because the daemon was off runs once when it is back.
- Output is kept in `tasks/<name>/last.log` (up to 1 MB) and the history in `runs.jsonl`.
- `zod-daemon runtime use /path/to/bun` uses a Bun you already have; `ZOD_DAEMON_BUN` does the same from the environment.
- A routine can call every tool the daemon has, so only add routines you trust; they run as you.

## The blind controller's model pack

The [blind controller](https://github.com/zodagent/zod-blind-controller) is a 931-weight network that proposes the next order for an agent harness (which tool, model or agent to use on which objective, or to wait, check or finish). It is published as a **model pack**: one JSON data file, never code, specified in that repository's [`MODEL_PACK.md`](https://github.com/zodagent/zod-blind-controller/blob/main/MODEL_PACK.md). The daemon downloads it, checks it and keeps it in its own folder (`models/`). The code is the `modelpack` package (Go standard library only).

```bash
zod-daemon model install     # download, check and install the latest pack; says which step failed if one does
zod-daemon model status      # what is installed, whether it still checks out, how the last attempt went (--json for scripts)
zod-daemon model remove      # delete it
zod-daemon model auto on     # let a running daemon fetch and update it by itself (off by default)
```

- **Shadow only, always.** The daemon treats every pack as shadow-only, whatever the pack says about itself (`status.mode: "promoted"` is information, not permission), and nothing in the daemon lets it act. **Nothing runs the model yet**: the daemon keeps it and checks it, and does not build its 48 inputs. Running a pack makes no network call, and nothing the controller sees is logged or sent.
- **The steps, in order:** *download* (the manifest is refused above 100 KB, the pack above 2,000,000 bytes; https only, plain http only for this computer; a redirect may not leave the host), *manifest* (the file path must be exactly `packs/<name>.pack.json`: no `../`, no other address), *verify* (the file's SHA-256 against the manifest's), *validate* (shape, sizes, finite bounded weights, status, the weights' hash and the protocol hash against this daemon's own protocol table), *self-test* (the pack's 24 conformance vectors through this daemon's own forward pass: every logit within 1e-9, the same order), *install* (written next to the old file and renamed over it). Any failure leaves what was installed as it was.
- **Checked again every time it is loaded**, so a stored file that was damaged or edited is ignored and says so (`model install` repairs it).
- **Retries.** After a failed attempt the daemon makes no automatic new attempt for 30 minutes (the record is kept on disk, so a restart does not reset it). Asking by hand with `model install` is never held back.
- **The background check is off.** Nothing is contacted for the model until you ask. `zod-daemon model auto on` (or `"modelAutoUpdate": true` in `config.json`, or `ZOD_DAEMON_MODEL_AUTOUPDATE=1`, which wins over the file) lets a running daemon look a few minutes after it starts and then at most once a day, and only while it is not paused.
- **Where it comes from.** `https://raw.githubusercontent.com/zodagent/zod-blind-controller/main/model/` by default. `ZOD_DAEMON_MODEL_URL` or `"modelUrl"` in `config.json` points it at another folder that holds `manifest.json` (a mirror, or a local server for tests).
- **What this does not protect against.** There is no signature: the SHA-256 in the manifest guards against a damaged download, not against someone who can change both the manifest and the pack in the repository (the specification says the same, section 7). Because a pack only holds numbers that are checked against a fixed shape, the worst a malicious one can do is make wrong proposals, which nothing acts on.

## Run it in Docker (servers and deployments)

```bash
export ZOD_DAEMON_TOKEN=$(openssl rand -hex 24)     # 32 or more characters; keep it
docker compose up -d                                # uses ghcr.io/zodagent/zod-daemon, or build with: docker build -t zod-daemon .
docker exec zod-daemon zod-daemon status            # the CLI works inside the container
```

- The container listens on `0.0.0.0:8785` and the compose file publishes it on the host's loopback only. To reach it from other computers, put a TLS reverse proxy (Caddy or nginx) in front. Never publish the port to the internet without TLS.
- On a network the daemon is stricter: the extension's pairing token is **not** handed out, and every request needs the admin token (`ZOD_DAEMON_TOKEN`, or `docker exec zod-daemon zod-daemon token`).
- To connect your Chrome to a daemon in a container or on a server, open the Zod Browser extension's popup, **Advanced**, and set the address (for example `https://daemon.example.com`) and the admin token.
- State (token file, config, log) is in the `/data` volume. Settings by environment: `ZOD_DAEMON_HOST`, `ZOD_DAEMON_PORT`, `ZOD_DAEMON_TOKEN`, `ZOD_DAEMON_DIR`.
- A container has no Chrome, so today the browser tools only work through a remote extension connection like the one above. In the container run `docker exec zod-daemon zod-daemon runtime install` once to enable routines (the volume keeps it). Files and shell are off in a container unless you set `ZOD_DAEMON_FILES=1` / `ZOD_DAEMON_SHELL=1`.

## How it is safe

- Listens on `127.0.0.1` only, unless you set `ZOD_DAEMON_HOST` (the container does). Beyond this computer it hands out nothing and every request needs the admin token.
- The control API and `/mcp` need the admin token (a 0600 file in the daemon's folder, never served over HTTP).
- A web page may call it only if you allowed its address (`zod-daemon origin add https://...`) and then paired it with a one-time code. Any other page gets 403, even with the token.
- The extension pairs with a token that changes every run and only hands out to the extension.
- The connected extension may ask the daemon for a one-time pairing code for the web app (`POST /api/browser/pair-code`), so the app in the extension's side panel pairs with nothing typed. It must come from `chrome-extension://<the id the connected extension said in its hello>` and hold the pairing token; a web page can never send that origin, and on a network the admin token is needed. On a computer other people also log in to, switch it off: `zod-daemon access pairing off` (`zod-daemon pair` still works).
- `pause` stops every tool call and tells the extension to stand down; `stop` ends the process.

## Build from source

```bash
./build.sh 0.1.0     # Go only; builds all five systems from Linux into dist/
go test ./...
```

## Not done yet

- **Managing routines from the Zod app.** The command line and the control API (`/api/daemon/tasks`) have them; the app's Settings do not show them yet.
- **Running the blind controller.** The model pack is downloaded, checked and kept (above), but nothing builds its 48 inputs from the daemon or runs it, and it may never act.
- **A real terminal (PTY).** Commands run without a TTY. Not built.
- **macOS and Windows:** built, not run. Autostart uses a LaunchAgent (macOS) and the per-user Run key (Windows) in each system's documented format, untested. The binaries are unsigned: expect a Gatekeeper or SmartScreen warning.
- **Signed installers.** The install scripts check `checksums.txt` from the same release (a bad download), not the signature (the daemon's own updates do). Whoever holds the signing key can publish updates every daemon will accept.

## License

MIT.
