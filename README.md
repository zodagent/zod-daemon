<div align="center">

# Zod Daemon

**One small program that gives any AI agent tools on your computer: your Chrome, your files, a terminal, the web and scheduled jobs.**<br>
An open source MCP server in a single Go binary. No runtime to install, no cloud, no account. Self-hosted, with Docker if you want a server.

[![MIT license](docs/badges/license.svg)](LICENSE)
[![Version 0.8.2](docs/badges/version.svg)](https://github.com/zodagent/zod-daemon/releases/latest)
[![Written in Go](docs/badges/go.svg)](go.mod)
[![Linux, macOS, Windows, Docker](docs/badges/platforms.svg)](#install)
&nbsp;[⭐ Star on GitHub](https://github.com/zodagent/zod-daemon/stargazers)

### [**⬇ Install**](#install) &nbsp;·&nbsp; [Website](https://www.zodagent.com) &nbsp;·&nbsp; [Docs](https://www.zodagent.com/resources/docs) &nbsp;·&nbsp; [The Chrome extension](https://github.com/zodagent/zod-browser-extension) &nbsp;·&nbsp; [The web app](https://zodagent.github.io/zod-pwa/)

<img src="docs/images/cli-control.webp" alt="A terminal: zod-daemon status shows it running on its port with tools on; pause switches the tools off; resume switches them back on; access shows files and shell are on" width="860">

</div>

The Zod daemon is a background program (one binary of about 8 MB, written in Go, nothing else to install) that gives Zod, and any [MCP](https://modelcontextprotocol.io) client such as **Claude Code, Cursor or Claude Desktop**, **64 tools** on your computer. It serves the **browser tools** through the [Zod Browser extension](https://github.com/zodagent/zod-browser-extension) (tabs, pages, forms, bookmarks, history, downloads, logged in as you), **file and shell tools** for the whole computer, **web search and page reading**, and **relays**: scheduled jobs that can use other MCP servers as **connected apps**. It has a command line, a local control API and an MCP endpoint, and it can start at login.

**Status: early (0.11.14).** Tested on Linux, including against the real Chrome extension. The macOS and Windows builds compile and are published, but nobody has run them yet; see [Not done yet](#not-done-yet).

## Why it is different

- **One binary, no runtime.** `curl | sh`, and it is installed, checked, started and set to start at login. No Node, no Python, no Docker unless you want it. The routines runtime (Bun) is downloaded once, and only if you use routines.
- **It is the MCP server and the hub in one.** Agents reach it over stdio (`zod-daemon mcp`) or HTTP (`POST /mcp`); the Zod web app pairs with it once; the Chrome extension joins it by itself. One process, three doors.
- **Your real Chrome, not a bot browser.** With the extension, an agent uses your logged-in Chrome in a window of its own, without taking your tabs.
- **Safe by default, switchable by you.** It listens on `127.0.0.1` only. Every call needs an admin token kept in a private file. Files and shell are a switch you control, and `zod-daemon pause` turns every tool off in one command.
- **It updates itself, and only to what the owner signed.** A new release is installed only if its checksums carry a valid **ed25519 signature** from the owner's key (the public key is built into the program). A bad signature, a changed file or an unsigned release changes nothing.
- **Other people's MCP servers, through the same door.** Start any stdio MCP server as a connector and its tools appear next to the daemon's own.
- **Small on purpose.** The Go standard library and one WebSocket library, no CGO, five targets built from one Linux machine.

## Install

Linux and macOS:

```bash
curl -fsSL https://github.com/zodagent/zod-daemon/releases/latest/download/install.sh | sh
```

Windows (PowerShell):

```powershell
irm https://github.com/zodagent/zod-daemon/releases/latest/download/install.ps1 | iex
```

The script downloads the binary for your computer, checks its SHA-256 against `checksums.txt`, installs it (`~/.local/bin`, or `%LOCALAPPDATA%\zod-daemon` on Windows), sets it to start at login and starts it. If the `claude` command is there, it also registers the daemon with Claude Code as the MCP server `zod-browser` (an entry of that name that points somewhere else is replaced; `ZOD_DAEMON_NO_CLAUDE=1` skips this), so a new Claude Code session has the tools with nothing to type. Then install the [browser extension](https://github.com/zodagent/zod-browser-extension/releases/latest): it finds the daemon by itself within seconds.

You can also download a binary from the [releases](https://github.com/zodagent/zod-daemon/releases) page and run `zod-daemon start`, or [run it in Docker](#run-it-in-docker-servers-and-deployments).

| System | Binary |
|---|---|
| Linux | `zod-daemon_linux_amd64`, `zod-daemon_linux_arm64` |
| macOS | `zod-daemon_darwin_arm64`, `zod-daemon_darwin_amd64` |
| Windows | `zod-daemon_windows_amd64.exe` |
| Docker | `ghcr.io/zodagent/zod-daemon` |

## How it fits together

```mermaid
flowchart LR
  subgraph agents["Agents and apps"]
    cc["Claude Code, Cursor,<br/>Claude Desktop, any MCP client"]
    app["Zod web app<br/>(pairs once)"]
    cli["zod-daemon CLI"]
  end
  cc -- "MCP: stdio (zod-daemon mcp)<br/>or HTTP POST /mcp" --> d
  app -- "control API, one-time code" --> d
  cli -- "control API, admin token" --> d
  d["<b>zod-daemon</b><br/>127.0.0.1:8780-8789"]
  d -- "WebSocket" --> ext["Zod Browser extension<br/>your own Chrome"]
  d --> fs["Files and shell<br/>(a switch)"]
  d --> web["web_search, web_fetch"]
  d --> conn["Connectors<br/>other MCP servers"]
  d --> routines["Routines<br/>JavaScript on a schedule (Bun)"]
```

| Part | What it is | Repository |
|---|---|---|
| **The daemon** | this program: MCP server, hub, files, terminal, routines | this repository (MIT) |
| **The Chrome extension** | the agent's hands in your own Chrome | [zod-browser-extension](https://github.com/zodagent/zod-browser-extension) (MIT) |
| **The web app** | the chat and everything you see | [zod-pwa](https://github.com/zodagent/zod-pwa) |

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
zod-daemon password set|clear|status  the password a browser can log in with (here or from another computer); kept as a PBKDF2 hash
zod-daemon pairings [list|revoke <id>|--all]   the browsers paired, one token each; revoke one without touching the others
zod-daemon sessions [list|clear]      what MCP clients did through the daemon, and what the saving layer spared them
zod-daemon runtime install|use|status|remove   the JavaScript runtime (Bun) for routines
zod-daemon task add|list|run|logs|enable|disable|remove   routines on a schedule
zod-daemon model status [--json]|install|remove|auto [on|off]   the blind controller's model pack (unreleased, see below)
zod-daemon access [files|shell|computer|pairing on|off]  the file, shell and computer tools, and self-pairing: show or switch
zod-daemon tools                      the tools it offers
zod-daemon status --check             exits 1 when it is not running (container health checks)
zod-daemon mcp                        MCP over stdio (starts the daemon if needed)
```

The daemon keeps its files (admin token, state, log, config, routines) in its own folder: `~/.config/zod-daemon` on Linux, `~/Library/Application Support/zod-daemon` on macOS, `%AppData%\zod-daemon` on Windows. `ZOD_DAEMON_DIR` changes it.

## The tools

64 tools, in five groups. `zod-daemon tools` prints the list with their descriptions.

| Group | Tools | Notes |
|---|---|---|
| **Browser (35)** | `browser_status`, `browser_tabs`, `browser_open`, `browser_navigate`, `browser_snapshot`, `browser_find`, `browser_wait_for`, `browser_wait`, `browser_hover`, `browser_click`, `browser_type`, `browser_fill`, `browser_select`, `browser_press`, `browser_scroll`, `browser_eval`, `browser_activate`, `browser_screenshot`, `browser_close_tab`, `browser_tab_actions`, `browser_windows`, `browser_tab_groups`, `browser_bookmarks`, `browser_history`, `browser_downloads`, `browser_recently_closed`, `browser_upload`, `browser_batch`, `gmail_send`, `instagram_dm`, `whatsapp_send`, `linkedin_message`, `browser_settle`, `browser_act`, `run_script` | Through the [Chrome extension](https://github.com/zodagent/zod-browser-extension), in your own logged-in Chrome |
| **Files (7)** | `fs_list`, `fs_stat`, `fs_read`, `fs_write`, `fs_mkdir`, `fs_move`, `fs_delete` | [Files and terminal](#files-and-terminal) |
| **Shell (6)** | `shell_run`, `shell_start`, `shell_read`, `shell_write`, `shell_stop`, `shell_list` | [Files and terminal](#files-and-terminal) |
| **Computer (14)** | `computer_screenshot`, `computer_screen_size`, `computer_move`, `computer_click`, `computer_drag`, `computer_mouse`, `computer_wait`, `computer_type`, `computer_key`, `computer_scroll`, `computer_batch`, `computer_pick_file`, `computer_windows`, `computer_focus` | The whole desktop, not just Chrome: [Computer use](#computer-use) |
| **Web (2)** | `web_fetch`, `web_search` | [Web tools](#web-tools) |

Plus whatever **connectors** you start, named `<id>__<tool>`.

## Use it from an MCP client

Over stdio (Claude Code, Cursor, Claude Desktop):

```bash
claude mcp add --scope user zod-daemon -- zod-daemon mcp
```

Any other client: a stdio server with the command `zod-daemon` and the argument `mcp`. Use the full path from `which zod-daemon` if the client does not see your `PATH`.

Over HTTP: `POST http://127.0.0.1:<port>/mcp` with `Authorization: Bearer <zod-daemon token>` and one JSON-RPC message per request. The port is in `zod-daemon status`.

<p align="center"><img src="docs/images/cli-mcp.webp" alt="A curl call to the daemon's /mcp endpoint running shell_run, and its JSON answer; below it, the first lines of zod-daemon tools" width="860"><br><sub>A real call over HTTP: <code>shell_run</code> through <code>/mcp</code>, then the first lines of <code>zod-daemon tools</code>.</sub></p>

## Sessions of MCP clients and what the daemon saves them

Every MCP client's calls are kept as a session (`~/.config/zod-daemon/sessions/<id>.jsonl`, mode 0600): the tool, a clipped copy of the arguments and of the answer (a long text cut, anything named like a secret or shaped like a key hidden, images left out). The web app shows each as a read-only chat. `zod-daemon sessions` lists them, `zod-daemon access sessions off` stops recording.

Every answer to an MCP client also goes through a small saving layer, so Claude Code, Cursor and the rest spend fewer tokens through the daemon:

| What | How it works | Switch off for a call |
|---|---|---|
| Compact answers | a JSON answer loses its indentation | none (same data) |
| An unchanged file | `fs_read` of a file this session read and that has not changed (size and time) answers with a short note | `fresh: true` |
| The same picture or page | `browser_screenshot`, `computer_screenshot` and `browser_snapshot` that come out identical to the session's last one answer with a note, not the picture | `fresh: true` |
| The same web request | `web_fetch` / `web_search` repeated within 90 s is answered from the first | `fresh: true` |

It is counted in bytes (what the tools answered against what the client was given) per session and in all: `GET /api/daemon/savings`, the status, `_meta.zod` on each answer. Bytes are not tokens and not money, and the numbers depend entirely on how an agent behaves: measure on your own sessions. One scripted run of 4 calls (one file read twice) spared 46.7%; that is that script, not a promise. The saving the Zod app gets from its decision models picking steps (delegation) is now reachable by an MCP client, through the hub sidecar below. **There is no measured number for it in this repository**: the measurement is in zod-pwa (`research/full-harness/DELEGATION_MEASURED.md`), and it says where there is a saving and where there is not.

### The hub (`zod_start`, `zod_next`, `zod_stop`, `zod_listen`, `zod_hub`)

The agent of the Zod app lives in the daemon, written in Go (`hub/`): the decision models choose each step, the chat model only writes words and the arguments a decision model could not read off the request. Chats, settings, skills, routines and the model keys are the daemon's files (`hub/files`, `hub/secrets.json`); the web app is its front end. Bun is the runtime of routines only.

- **The web app** talks to it through the daemon (`POST /api/daemon/hubhost/call`, `GET /api/daemon/hubhost/events`). A paired browser's token is the owner; the admin token (the CLI, MCP clients on this computer) is a third-party agent, which may do what the person can (every route, through `zod_hub`; all of Zod's tools).
- **Stopping one step** (`POST /api/stop-step {runId, step}` of the hub, `step` is the id its `tool_start` event gave) ends that tool alone, with every process its command started, and answers `{ok, stopped}`; the reply goes on, its model is told the person stopped it, and the same call is not run again in that reply. Its `tool_end` has `stopped: true`. A step waiting for an OK counts as refused.
- **Choosing a folder** (`POST /api/workspace/pick {title?, start?}` of the hub) opens the system's own folder window on this computer and answers `{ok, path}`, `{ok: false, cancelled: true}` or an error: the desktop portal on Linux (zenity or kdialog without one), `choose folder` on macOS, the folder dialog on Windows. A daemon with no desktop (Docker, a server) says it cannot. macOS and Windows build; they were not run.
- **Attachments are paths.** The app never uploads a file: `POST /api/workspace/pick-files` opens the same window for files and answers `{ok, paths}`, and the message ends with the list of paths. The file tools may look at what was attached, also outside the chat's folder. `GET /api/workspace/picture?path=` gives a picture file for its preview. A pasted screenshot has no file, so `POST /api/workspace/paste-picture {data}` (base64, 12 MB at most) keeps it in the `pasted` folder of the daemon's own folder and answers `{ok, path}`; nothing deletes it by itself.
- **An MCP client** gets `zod_start {task, tools?}`: Zod's decision models pick every step that needs no words and run it with this daemon's tools, and the client's own model is asked only to write (the reply, arguments, a step it was unsure of, a summary). The ask comes back as the tool's answer; `zod_next {run, answer}` answers it. A run belongs to its session. `zod_listen` lets a client that the person told to listen answer the model's part of the person's own chats while it listens. `zod_hub` calls any route of the hub as the person's window does.
- **Approvals** are the owner's: a gated call waits for the owner's window; with no window open a client's call is refused at once (and left in the bell), and the client's own answer is never an approval. Auto mode runs without asking, on purpose.
- **Automations are decision-first.** `browser_act` and `computer_act` (desktop, Linux accessibility: `computer_controls` lists a window's named controls) hand the goal to the hub's decision harness: the decision model chooses each step from what is on the screen, failed steps are retried after a wait, a click that did nothing is set aside, "done" is checked against the screen before it is reported, and the chat model is consulted for one step only when the decision model is unsure. What sends, pays or deletes stops unless `allowSend`.
- Long jobs are split into parts by the decision model (parts that do not depend on each other run together, what was asked for is checked against the results, a plan that worked is kept); background agents only look; `plan_update` keeps the checklist the window draws.
- The hub's tests are in `hub/` (a scripted provider and decision model) and `hubhost_test.go` (through the daemon's own tools and routes).

## Who may use it

- **The admin token** (a 0600 file): the command line and MCP clients on this computer.
- **A token per paired browser**: pairing with a one-time code or the password issues a new random token (only its SHA-256 is kept), named after the page, listed with `zod-daemon pairings`, revocable one by one.
- **A password** (`zod-daemon password set`, at least 12 characters, PBKDF2-HMAC-SHA256, 600,000 rounds, never shown or logged).
- **Guessing is limited**: 5 wrong pairings from an address, then it waits 30 s, doubling to 15 min.
- **Another computer**: set `host` in `config.json` (or `ZOD_DAEMON_HOST`) so it listens beyond this computer, set a password, and put TLS in front of it (a reverse proxy or a tunnel; the daemon does not do TLS itself). The app only accepts an https address for a remote daemon, and files and shell are off by default on an exposed daemon.

## The app's files

The app's chats, settings, memory, routines and model keys live in `~/.config/zod-daemon/hub/` (`files/<path>` and a private `secrets.json`). `GET /api/daemon/hub/index` lists them with a SHA-256 each; every change is a `store` event on `/api/daemon/events`, so any window sees it as it happens. A file the app replaces during its one-time move can be found in `hub/trash`.

## The Zod web app

The [web app](https://zodagent.github.io/zod-pwa/) is only the daemon's front end: its first screen walks through installing the daemon, logging in, setting a password and adding the extension, and the daemon keeps everything the app has (chats, settings, memory, routines, model keys, and what MCP clients did). Its chat can use your Chrome, your files and a terminal (each change asks first, as Settings says), and routines run on schedule even when the page is closed.

```bash
zod-daemon open      # opens the web app, already paired with this daemon (--print shows the link)
zod-daemon pair      # a one-time code and the same link
```

- The link carries a one-time code (after the `#`, which no server ever sees); the app trades it for a token of its own (not the admin token) and keeps that in this browser. With a password set (`zod-daemon password set`, or on the app's first screen after the first pairing) a browser can log in with it instead, which is also how a daemon on another computer is reached. The daemon allows only the web app's own address by default (`zod-daemon origin add <address>` for another), and a page still needs the code.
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

## Fast to use

- **MCP instructions and prompts**: on connect the daemon tells an agent how to work (scripts instead of single steps, the cheapest tool that works, desktop as the way out when the browser cannot, focus guards, native-dialog events, safety) and how to mix browser, desktop, files and shell in one script. It also offers MCP prompts (`prompts/list`, `prompts/get`): `zod-playbook`, `send-email-with-attachment`, `fill-form-and-upload`, `handle-native-dialog`, `desktop-task`.
- **Scripts: `run_script`, `browser_batch`, `computer_batch`** run a whole task in one call, browser and desktop steps together, with the decisions and waits in the script itself: `{if: COND, do: [...], else: [...]}`, `{repeat: N, do}`, `{while: COND, do, max}`, `{wait: COND, timeoutSec, onTimeout}`, `{set, value}`, `{inc}`, `{try, catch}` (catch gets `$error`), `{return}`, `{fail}`, `$name` / `${name}` in arguments, a step's own `set`, `retry`, `onError`, `ifVisible`. A condition is a text (is it on the page) or `{visible | gone | selector | url | title | eval | window | focused | var | lastOk | not | all | any}`. At most 400 steps and `timeoutSec` (default 120). Example, checked live in Chrome in one 4.5 s call: open a page, wait for its title, `if` a button is visible click it else fail, wait for a JavaScript condition, `while` a counter, `try` a click that fails and `catch` it, read a value, close the tab, return values.
- **`browser_batch` / `computer_batch`**: many steps, one call, one answer (stops at the first failure; screenshots come back as images). A step is `{"op":"click","target":"Send"}`; `op` is a tool name without its prefix.
- **`browser_upload`**: put a file into a page with no operating-system file picker: `{ "path": "/tmp/a.pdf", "target": "Attach files" }` (or a `ref`, or nothing for the page's own, even hidden, file input). Checked live in Chrome against a button, a file input by ref, and a hidden input.
- **`computer_pick_file`**: finishes a native file dialog that is already open (types the path, confirms); checked against a real GTK file dialog.
- **No dead ends**: a failing browser tool ends with the way round it (the computer tools), and the MCP instructions tell agents never to stop at "the browser won't let me".
- **`target`** on `browser_click`, `browser_type`, `browser_hover`, `browser_select` and in `browser_fill`'s fields: name what is on the page by its text or label, no snapshot or stale ref.
- **Small answers**: an action's `after` snapshot lists its elements only when the page is small or the address changed; `verbose: true` gives the lot.
- **`then: "screenshot"`** on any browser or computer action shows the result in the same call.
- **`space: "shot"`** on `computer_click`, `computer_move`, `computer_drag`, `computer_scroll`: coordinates read off the last (shrunken) screenshot, no arithmetic.
- **Batches follow the tab**: a step runs in the tab the steps before it opened or went to (`tabId: "$last"`, or `"$2.tabId"` for step 2's), and `browser_close_tab` on a tab that is already gone answers `closed: false, reason: "gone"` instead of failing.
- **`shotId`**: every screenshot says its `shotId`; pass it with `space: "shot"` to click in that picture's pixels even after newer screenshots. `computer_screenshot` also takes `region: [x, y, width, height]`.
- **Sending, waiting, events**: `browser_type` with `send: true` (or `submit: "auto"`) clicks the page's Send button when there is one (a mail body takes Enter as a new line) and otherwise presses Enter, and says which. `then: { waitFor: "text", screenshot: true }` waits and shows. A click that opens a native window (a file picker) answers `events: [{type: "fileChooserOpened", ...}]` so nobody clicks twice; `computer_pick_file` then finishes it (it focuses the dialog, types the path and confirms; checked against Chrome's real "Open File" dialog on GNOME). `browser_settle` waits until the page is quiet (loaded, text unchanged for `quietMs`, no request in flight, no timer of up to 5 s waiting to fire), and `browser_wait_for` also takes `urlContains`, `titleContains` and `networkIdle`. Timers and requests are counted by a small script the extension puts only into tabs the agent opens or acts in (from the moment it first acts there; a timer set before that, or one longer than 5 s, is not seen). Checked live: it waited for a load-time timer and for a timer a click started. `browser_windows` reports `focused: false` when another program has the focus and `null` when it cannot tell which Chrome window it is. Batch steps take `set`, `ifVisible`, `retry`, `onError: "continue"`; only the last screenshot comes back unless `screenshots: "all"`.
- **Recipes**: `gmail_send {to, subject, body, attachments, send}` (draft unless `send: true`; checked on real Gmail: compose opened, the attachment's chip showed, draft discarded, nothing sent), and `instagram_dm`, `whatsapp_send`, `linkedin_message`, which open the conversation, type once, check the text is there exactly once and send only with `send: true`. Those three were checked against local copies of a message box (typed once, sent once) but their selectors are NOT verified on the real sites (opening a thread would send read receipts to a real person); `url` opens another address instead.
- **`browser_act {goal}`** (needs a language model you configure: `ZOD_DAEMON_LLM_URL` an OpenAI-compatible chat address or `https://api.anthropic.com/v1/messages`, `ZOD_DAEMON_LLM_KEY`, `ZOD_DAEMON_LLM_MODEL`; the page's text is sent to it, so it is off until you set them; for the systemd service use `systemctl --user edit zod-daemon`): a loop of look at the page, ask the model for one step, do it. Steps that send, post, pay or delete stop the loop unless `allowSend: true`; uploads only of files named in the goal. The loop, the guard and the wire formats are tested (with a scripted model, also end to end in Chrome); how well a real model drives a real site is not.
- **`browser_fill` on date fields** (`date`, `time`, `datetime-local`, `month`, `week`) takes any common format ("15/01/2026", "3pm", "Jan 15, 2026"), sets it the way the picker would, fires input and change, reads it back and answers `verified: true`; a value the page refuses is an error, an out-of-range one a warning (extension 1.19.7; the normaliser has a node test, `node test/temporal.test.js`, in the extension repo).
- **`browser_eval`** takes a single expression (`document.title`) without `return`.
- Open MCP sessions learn about new or removed tools by themselves (`notifications/tools/list_changed`).

## Computer use

`computer_*` tools control the whole desktop (any app, native file pickers included): a screenshot, the mouse and the keyboard. Coordinates are screen pixels as `computer_screen_size` reports them (0,0 top left); a screenshot is in those pixels unless `maxWidth` shrinks it (its `scale` says by how much). A switch like files and shell: `zod-daemon access computer on|off`, `ZOD_DAEMON_COMPUTER=1|0`; on by default on a daemon that listens on this computer only, off beyond it.

- **Linux** (tested on Ubuntu GNOME, Wayland): input is written natively to `/dev/uinput` (a virtual keyboard and an absolute pointer; no helper program). The user needs the right to open `/dev/uinput` (`sudo setfacl -m u:$USER:rw /dev/uinput`, or a udev rule; the tool's error says how). Screenshots use the desktop portal; GNOME may ask the person once to allow it, and only they can approve. On X11 `scrot`, `maim`, `import` or `gnome-screenshot`, and `xdotool` for input, are used when present (not tested). Typing assumes a US keyboard layout; characters outside ASCII are entered with Ctrl+Shift+U (GTK apps). Verified on GNOME Wayland against a GTK test window: pixel-exact move and click (left, right, double), scroll, drag, typing, key chords and screenshots. Windows, focus and controls by name come from the accessibility bus (AT-SPI): `computer_windows`, `computer_focus`, a `window` guard on every input tool, `computer_click {name}` (presses the control through its accessibility action, no coordinates). A Wayland program cannot say where its window is, so a window of unknown position is never clicked by coordinates or cropped: the tools say so. `computer_focus` uses the accessibility focus request and, where the desktop ignores it, holds Alt and taps Tab.
- **Cleanup**: the virtual keyboard and pointer exist only while in use: they are let go after 60 s idle (and when the daemon stops) and made again on the next call.
- **Testers wanted for Windows and macOS: [exactly what to run](docs/TESTING_WINDOWS_MACOS.md).**
- **macOS: written from Apple's documentation, NOT YET RUN** (no Mac was available): `screencapture`; the pointer and keys are CoreGraphics events posted by `osascript -l JavaScript`; typing is System Events `keystroke`; windows come from `CGWindowListCopyWindowInfo`. macOS asks the person once for Screen Recording (screenshots, window titles) and Accessibility (mouse, keyboard, controls by name) for the program that runs the daemon; only they can grant it.
- **Windows: written from Microsoft's documentation, NOT YET RUN** (no Windows machine was available): one long-lived PowerShell compiles a small user32 helper (`SetCursorPos`, `mouse_event`, `keybd_event`, `SendInput` with `KEYEVENTF_UNICODE` for any text), takes screenshots with `System.Drawing`, lists windows with `EnumWindows` and finds controls by name with UI Automation. It is DPI aware (coordinates are physical pixels) and covers the main display. No permission dialog exists on Windows; a program running as administrator ignores input from one that is not.

## Web tools

`web_fetch {url, maxChars}` reads a page as plain text and `web_search {query, limit}` looks something up (DuckDuckGo's plain page, no key). Both refuse addresses on this computer or its network, checked when the connection is made.

## Relays: jobs and the apps they use

The Zod app shows routines and connectors as one feature, **Relays**: a relay says when it runs, which apps it uses and what it does, and the **connected apps** are the MCP servers below. Underneath they stay two engines, described in the next two sections, and one connected app can serve many relays and every chat. The app's API is in [docs/relays-api.md](docs/relays-api.md): `GET /api/relays`, `GET /api/relays/{id}`, `POST /api/relays/op`, `POST /api/relays/apps/{id}/connect|disconnect|remove`. In a chat the tools are `relay_save`, `relay_list`, `relay_run`, `relay_toggle` and `relay_remove`; their old names (`routine_*`) still work.

## Routines: JavaScript tasks on a schedule

The daemon can run your own JavaScript on a schedule, even when no browser or app is open, with the daemon's tools at hand. It runs them with [Bun](https://bun.sh), which it downloads once (checked against the SHA-256 list Bun publishes with the release):

```bash
zod-daemon runtime install                                   # one time, about 30 MB
zod-daemon task add tabs ./tabs.js --every 30m               # or: --daily 09:30   [--timeout 5m]
zod-daemon task run tabs                                     # run it now and see the output
zod-daemon task list | logs <name> | enable <name> | disable <name> | remove <name>
```

A routine is a `.js`, `.mjs` or `.ts` file. The helper `zod-daemon` is importable by name, and calls the same tools an MCP client has:

```js
import { tool, tools, log } from 'zod-daemon'
const list = await tools()
log('the daemon offers', list.length, 'tools')
const r = await tool('shell_run', { command: 'uname -sm' })
log('this computer:', r.stdout.trim())
```

<p align="center"><img src="docs/images/cli-routine.webp" alt="A terminal: zod-daemon runtime use, task add hello every 30m, task run hello printing 'the daemon offers 41 tools' and the computer's kernel, and task list" width="860"><br><sub>That routine, run for real: added, run by hand (14 ms), and scheduled.</sub></p>

- Each routine runs in its own process, in its own folder (`tasks/<name>`), with `ZOD_DAEMON_URL`, `ZOD_DAEMON_TOKEN` and `ZOD_TASK` set. It is stopped at its timeout (default 5 minutes), with everything it started.
- A task that is already running is not started twice, and at most 4 run at once.
- While the daemon is **paused** no routine starts; due routines run when you resume. A routine missed because the daemon was off runs once when it is back.
- Output is kept in `tasks/<name>/last.log` (up to 1 MB) and the history in `runs.jsonl`.
- `zod-daemon runtime use /path/to/bun` uses a Bun you already have; `ZOD_DAEMON_BUN` does the same from the environment.
- A routine can call every tool the daemon has, so only add routines you trust; they run as you.

## Connectors: other MCP servers, through this daemon

The daemon can start other MCP servers (stdio) and offer their tools next to its own, named `<id>__<tool>`. The Zod web app's Connectors screen lists a few well-known ones (they need Node's `npx` on the computer) and can start your own command. Starting one runs a command here, so it needs shell access (`zod-daemon access shell on`) and only the admin API can do it, never an agent calling tools. The ones that were on start again with the daemon; the list is `connectors.json` in the data folder.

```
POST /api/daemon/connectors                       the running ones and the catalog
POST /api/daemon/connectors/connect   {"id":"memory"}   or {"id":"mine","command":"npx","args":["-y","some-mcp"],"env":{}}
POST /api/daemon/connectors/disconnect | remove   {"id":"memory"}
```

## The control API

Everything the command line does goes through a local HTTP API on the daemon's port. All of it needs the admin token (or, for a paired web page, the access it earned with its one-time code).

| Endpoint | What |
|---|---|
| `/mcp` | MCP over HTTP, one JSON-RPC message per request |
| `/api/daemon/status` | the same as `zod-daemon status --json` |
| `/api/daemon/pause`, `/resume`, `/restart`, `/quit` | control the daemon |
| `/api/daemon/activity` | who called which tool, newest calls and the clients table (JSON; [Activity feed](#activity-feed)) |
| `/api/daemon/events` | the same as a live Server-Sent Events stream, plus status changes |
| `/api/daemon/update` | check for, and install, a signed update |
| `/api/daemon/pair-code` | a one-time code for a web page |
| `/api/daemon/tasks`, `/tasks/save`, `/tasks/set`, `/tasks/remove`, `/tasks/run`, `/tasks/log` | routines |
| `/api/daemon/connectors`, `/connectors/connect`, `/connectors/disconnect`, `/connectors/remove` | connectors |
| `/api/browser/hello`, `/api/browser`, `/zod-browser` (WebSocket) | how the Chrome extension finds and joins the daemon ([protocol](https://github.com/zodagent/zod-browser-extension/blob/main/PROTOCOL.md)) |

## Activity feed

So the Zod app can show what is happening on this computer (including what an MCP client such as Claude Code is doing), the daemon keeps the last 500 tool calls **in memory** and a table of who made them. It is lost when the daemon restarts. **It keeps who, which tool, when, ok or not, how long and a short error: never a call's arguments or its result.** It is separate from the numbers-only `observed` block of the status, and nothing reads it to decide or do anything.

Both routes need the admin token, like every `/api/daemon/` route (`Authorization: Bearer <token>`, and an allowed Origin if there is one). A browser's `EventSource` cannot send that header: read the stream with `fetch()` and its body reader.

**Who a call is from (`client`).** An MCP client is named by the `clientInfo.name` / `version` of its `initialize` request (`mcp-client` if it never said). Because `/mcp` is one request per message, the daemon answers `initialize` with an `Mcp-Session-Id` header (as the MCP transport allows) and a client sends it back; `zod-daemon mcp` (stdio) does this by itself, and a client that ignores the header is told apart by the connection it initialised on. Calls from a web page (any request with an `Origin`, so the Zod app in a tab or in the extension's side panel) are `zod-app`. A routine (the `zod-daemon` helper in routines sends `X-Zod-Client: routine` and `X-Zod-Task: <name>`) is `routine`. The label is only for the person to read; it grants nothing, the token does. A step run inside another call (a `run_script` / `browser_batch` / `computer_batch` step, a step of `browser_act` or of a recipe) keeps its parent's label and carries `"via":"script"`; it is recorded when it finishes, so before its parent.

### `GET /api/daemon/activity?since=N&limit=100`

```json
{
  "ok": true,
  "seq": 7,
  "now": 1798554711271,
  "items": [
    {"seq": 2, "t": 1798554711264, "tool": "browser_click", "client": "claude-code", "session": "mcp-7dd9e6a37427", "ok": false, "ms": 42, "error": "no such element"},
    {"seq": 6, "t": 1798554711270, "tool": "browser_tabs", "client": "claude-code", "session": "mcp-7dd9e6a37427", "via": "script", "ok": true, "ms": 0}
  ],
  "clients": [
    {"id": "mcp-7dd9e6a37427", "name": "claude-code", "version": "2.1.0", "since": 1798554711217, "last": 1798554711270, "calls": 4, "active": true},
    {"id": "routine:morning", "name": "routine", "version": "", "since": 1798554711268, "last": 1798554711268, "calls": 1, "active": false},
    {"id": "zod-app", "name": "zod-app", "version": "", "since": 1798554711266, "last": 1798554711266, "calls": 1, "active": false},
    {"id": "mcp-client", "name": "mcp-client", "version": "", "since": 1798554711265, "last": 1798554711265, "calls": 1, "active": false}
  ]
}
```

- `seq` is the latest sequence number (starts at 1, only goes up, starts again at 0 when the daemon restarts: a client that sees `seq` fall below what it has should reload). `now` is the daemon's clock, unix ms; all times (`t`, `since`, `last`) are unix ms.
- `items` are the calls newer than `since`, **oldest first**, at most `limit` (default 100, at most 500). With `since` missing or 0 you get the **newest** `limit` calls (a first look); with a later `since` you get the oldest `limit` after it, so following with `since=<last seq you have>` never skips one. The ring holds 500: older calls are gone. `items` is `[]` when there is nothing new.
- An item: `seq`, `t` (when the call finished), `tool`, `client` (the label above), `session` (the id of the row in `clients`), `ok`, `ms`, `error` (only when `ok` is false: the tool's error on one line, at most 120 characters, with the daemon's tokens and key-like strings taken out; it can still mention part of what was asked, such as an address, so treat it as the person's own data), and `via` (only `"script"`). A call that is still running is not listed yet.
- `clients` has one row per connection: an MCP session (`id` is its `Mcp-Session-Id`), `zod-app`, `routine:<task>`, `mcp-client` (callers that never said who they are, together). `active` is true when it made a call in the last 60 s; `last` is its last call (or `since` before its first). The newest-active come first; at most 64 rows are kept.

### `GET /api/daemon/events` (Server-Sent Events)

```
: open

event: status
data: {"ok":true,"app":"zod-daemon","paused":false,...}        the same JSON as /api/daemon/status

event: activity
id: 7
data: {"seq":7,"t":1798554711270,"tool":"browser_batch","client":"claude-code","session":"mcp-7dd9e6a37427","ok":true,"ms":1}

: ping
```

- `event: activity`: one per finished call (data: an item as above, `id:` is its `seq`).
- `event: status`: sent once when the stream opens, then whenever the daemon is paused or resumed, a web page pairs, or the extension connects or disconnects.
- `: ping`: a comment every 20 s so that a quiet stream is not taken for a dead one.
- A new stream gets only what happens from then on. A reconnecting client sends `Last-Event-ID: <last seq>` (EventSource does this by itself; with `fetch` send the header, or `?since=<seq>`) and is first sent the calls it missed that the ring still holds. A stream that stops reading for 10 s is dropped. Closing the connection frees everything the stream held.

## The blind controller's model pack

> **On `main`, not in a tagged release yet.** The latest release when this was written, v0.8.3, does not have the `model` command.

The [blind controller](https://github.com/zodagent/zod-blind-controller) is a 931-weight network that proposes the next order for an agent harness (which tool, model or agent to use on which objective, or to wait, check or finish). It is published as a **model pack**: one JSON data file, never code, specified in that repository's [`MODEL_PACK.md`](https://github.com/zodagent/zod-blind-controller/blob/main/MODEL_PACK.md). The daemon downloads it, checks it and keeps it in its own folder (`models/`). The code is the `modelpack` package (Go standard library only).

```bash
zod-daemon model install     # download, check and install the latest pack; says which step failed if one does
zod-daemon model status      # what is installed, whether it still checks out, how the last attempt went (--json for scripts)
zod-daemon model remove      # delete it
zod-daemon model auto on     # let a running daemon fetch and update it by itself (off by default)
```

- **Shadow only, always.** The daemon treats every pack as shadow-only, whatever the pack says about itself (`status.mode: "promoted"` is information, not permission), and nothing in the daemon lets it act. **Nothing runs the model yet**: the daemon keeps it and checks it, and does not build its 48 inputs. Running a pack makes no network call, and nothing the controller sees is logged or sent.
- **What the daemon notes about its own work (the first step towards feeding a pack, also shadow-only).** The admin status (`/api/daemon/status`) has an `observed` block: how many tool calls came out ok, failed or refused (a refusal carries a fixed reason: paused, a group switched off, no such tool), the failure rate over the last 20 calls, the failures in a row, how long the last call took, and how many routines are waiting for a free slot (now, and the most at once since the daemon started). **Numbers only**: no tool name, argument or result is kept, nothing reads them to act, and the pack is not fed from them. A step of `run_script` or `browser_act` counts as a call of its own next to the call that started it. They are raw counts, not the controller's inputs: which of them means which of the 48 inputs is a definition still to be written and tested, and the daemon has no model calls, prices or objectives, so most of the inputs have nothing here to be fed from. The counts start again from zero when the daemon restarts.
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
- To connect your Chrome to a daemon in a container or on a server, open the Zod Browser extension's popup, **Settings**, **Connection**, **Set address by hand**, and enter the address (for example `https://daemon.example.com`) and the admin token.
- State (token file, config, log) is in the `/data` volume. Settings by environment: `ZOD_DAEMON_HOST`, `ZOD_DAEMON_PORT`, `ZOD_DAEMON_TOKEN`, `ZOD_DAEMON_DIR`.
- A container has no Chrome, so today the browser tools only work through a remote extension connection like the one above. In the container run `docker exec zod-daemon zod-daemon runtime install` once to enable routines (the volume keeps it). Files and shell are off in a container unless you set `ZOD_DAEMON_FILES=1` / `ZOD_DAEMON_SHELL=1`.

## Configuration

| Environment | What it does |
|---|---|
| `ZOD_DAEMON_DIR` | the daemon's folder (token, state, log, config, routines, models) |
| `ZOD_DAEMON_PORT` | the port to listen on (default: the first free one of 8780 to 8789) |
| `ZOD_DAEMON_HOST` | the address to listen on (default `127.0.0.1`; a container sets `0.0.0.0`) |
| `ZOD_DAEMON_TOKEN` | the admin token (32 or more characters); needed beyond localhost |
| `ZOD_DAEMON_FILES`, `ZOD_DAEMON_SHELL`, `ZOD_DAEMON_COMPUTER`, `ZOD_DAEMON_PAIRING` | `1` or `0`: the file tools, the shell tools, the computer tools, the extension's self-pairing (wins over the file) |
| `ZOD_DAEMON_AUTOUPDATE` | `1` or `0`: self-update (wins over the setting) |
| `ZOD_DAEMON_BUN` | the Bun to run routines with |
| `ZOD_DAEMON_NO_EXTENSION` | `1`: the installers do not install the extension |
| `ZOD_DAEMON_NO_CLAUDE` | `1`: the installers do not register the daemon with Claude Code |
| `ZOD_DAEMON_MODEL_URL`, `ZOD_DAEMON_MODEL_AUTOUPDATE` | the model pack's source and background check (unreleased) |

## How it is safe

- Listens on `127.0.0.1` only, unless you set `ZOD_DAEMON_HOST` (the container does). Beyond this computer it hands out nothing and every request needs the admin token.
- The control API and `/mcp` need the admin token (a 0600 file in the daemon's folder, never served over HTTP).
- A web page may call it only if you allowed its address (`zod-daemon origin add https://...`) and then paired it with a one-time code. Any other page gets 403, even with the token.
- The extension pairs with a token that changes every run and only hands out to the extension.
- The connected extension may ask the daemon for a one-time pairing code for the web app (`POST /api/browser/pair-code`), so the app in the extension's side panel pairs with nothing typed. It must come from `chrome-extension://<the id the connected extension said in its hello>` and hold the pairing token; a web page can never send that origin, and on a network the admin token is needed. On a computer other people also log in to, switch it off: `zod-daemon access pairing off` (`zod-daemon pair` still works).
- `pause` stops every tool call and tells the extension to stand down; `stop` ends the process.
- Updates are installed only when signed (ed25519), and never while a routine or background command runs.
- `web_fetch` and `web_search` refuse addresses on this computer or its network, checked when the connection is made.

What it does not do: it does not stop an agent you connected from doing what you allowed it to do. With files and shell **on**, an agent can change or delete anything you can. Keep your MCP client's approvals on, switch what you do not need off (`zod-daemon access shell off`), and pause when you are not using it.

## FAQ

**Is this an MCP server for Claude Code and Cursor?** Yes. `claude mcp add --scope user zod-daemon -- zod-daemon mcp`, and any other MCP client takes a stdio server with the command `zod-daemon` and the argument `mcp`. It also answers MCP over HTTP at `/mcp`.

**Can an agent use my own Chrome, with my logins?** Yes, with the [Zod Browser extension](https://github.com/zodagent/zod-browser-extension). The agent works in a window of its own and never takes your tabs.

**Do I need Docker, Node or Python?** No. The daemon is one binary. Routines need Bun, which the daemon downloads once if you use them; connectors that run through `npx` need Node.

**Is it safe to give an agent a shell?** It is a switch, and on by default only on a daemon that listens on this computer alone. Turn it off with `zod-daemon access shell off`, and pause everything with `zod-daemon pause`. See [How it is safe](#how-it-is-safe).

**How is this different from the filesystem and shell MCP servers?** It is those, plus your real browser, web search, scheduled routines and other MCP servers behind one authenticated door, in one binary that updates itself from signed releases.

**Does it work on a server or in Docker?** Yes: files and shell are off by default there, and every request needs the admin token. There is no Chrome in a container, so browser tools work only through a remote extension connection.

**Where are my files and keys?** In the daemon's folder (see [Control it](#control-it)): the token in a private file, the config, the log, your routines. The daemon sends nothing anywhere except what a tool you call fetches, its update check on GitHub, and Bun's download.

## Build from source

```bash
./build.sh 0.8.3     # Go only; builds all five systems from Linux into dist/
go test ./...
```

`build.sh` runs `go vet` and the tests, builds Linux (amd64, arm64), macOS (arm64, amd64) and Windows (amd64) with `CGO_ENABLED=0`, writes `checksums.txt`, and signs it with your ed25519 key (`ZOD_DAEMON_UNSIGNED=1` builds without one; such a build cannot be installed by self-update).

| Path | What |
|---|---|
| `main.go`, `config.go` | the command line, the daemon's folder and settings |
| `server.go`, `mcp.go` | the HTTP server, the control API, the extension's socket, MCP over HTTP and stdio |
| `tools.go`, `fstools.go`, `shelltools.go`, `webtools.go` | the tools |
| `connectors.go` | other MCP servers as connectors |
| `tasks.go`, `tasks_api.go`, `schedule.go`, `runtime.go`, `sdk/` | routines, their schedule, the Bun runtime, the helper routines import |
| `selfupdate.go`, `release.go`, `cli_update.go`, `tools/sign` | signed self-update and the signing tool |
| `extension.go` | downloading and keeping the Chrome extension current |
| `autostart.go`, `detach_*.go`, `procgroup_*.go` | start at login, run in the background, stop a process and everything it started |
| `modelpack/`, `cli_model.go` | the blind controller's model pack (unreleased) |
| `observe/`, `observed.go` | numbers about the daemon's own tool calls and routine backlog, shown in the status (shadow-only, unreleased) |
| `install.sh`, `install.ps1`, `Dockerfile`, `docker-compose.yml` | the installers and the container |

## Not done yet

- **Managing routines from the Zod app.** The command line and the control API (`/api/daemon/tasks`) have them; the app's Settings do not show them yet.
- **Running the blind controller.** The model pack is downloaded, checked and kept (above), but nothing builds its 48 inputs from the daemon or runs it, and it may never act.
- **A real terminal (PTY).** Commands run without a TTY. Not built.
- **macOS and Windows:** built, not run. Autostart uses a LaunchAgent (macOS) and the per-user Run key (Windows) in each system's documented format, untested. The binaries are unsigned: expect a Gatekeeper or SmartScreen warning.
- **Signed installers.** The install scripts check `checksums.txt` from the same release (a bad download), not the signature (the daemon's own updates do). Whoever holds the signing key can publish updates every daemon will accept.

## Contribute

MIT licensed. Issues and pull requests are welcome, and the best pull request **removes** something. Run `go vet ./... && go test ./...` first. The daemon has one dependency (a WebSocket library), so a new one needs a very good reason.

If the daemon is useful to you, a ⭐ helps other people find it.

[![Star History Chart](https://api.star-history.com/svg?repos=zodagent/zod-daemon&type=Date)](https://star-history.com/#zodagent/zod-daemon&Date)

## License

MIT. See [LICENSE](LICENSE).
