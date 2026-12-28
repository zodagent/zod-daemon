# Field report: what agents hit in real use, and where each item stands

From a real session on Ubuntu GNOME (Wayland) with Claude Code over MCP: attach a file to an email and send it, then send a direct message. The first run took about 40 tool calls; the goal is one call, or one batch, per intent. This is the checklist that came out of it, with its status in daemon 0.9.10 and extension 1.19.5. (The original report named real people and chats; it is not published.)

| # | Problem | Status |
|---|---|---|
| 1 | The MCP tool list went stale after a daemon update | Fixed: the stdio proxy sends `tools/list_changed`. A proxy started on an older binary needs one `/mcp` reconnect. |
| 2 | Keys and clicks go to whatever window has the focus | Fixed on Linux: `computer_windows`, a `window` guard on every input tool, `focused` in results (accessibility bus). Windows and macOS: written, never run. |
| 3 | Nothing brings a window to the front on Wayland | Fixed: `computer_focus` (accessibility request, then Alt+Tab with Alt held). |
| 4 | `browser_windows` reported `focused:false` for everything | Fixed: false when another program has the focus, null when it cannot tell which Chrome window. |
| 5 | Screenshot scaling made clicks error-prone | Fixed: `space:"shot"` with `shotId`. |
| 6 | Whole-desktop screenshots capture private content | Fixed: `window` and `region` options (a window whose position Wayland hides is refused, not guessed). |
| 7 | Small input gaps | `computer_mouse` down/up added. |
| 8 | A click can stack many native file dialogs | Fixed: clicks return `events:[fileChooserOpened]`; `computer_pick_file` focuses the dialog, types the path and confirms; `browser_upload` avoids the dialog. |
| 9, 10 | Rich-text boxes got the text twice / stayed empty | Fixed in the extension (typed once, read back, `verified`), checked on a test editor that applies input late. |
| 11 | Stale refs | Fixed with `target` on click, type, hover, select, fill, upload. |
| 12 | Huge answers | Fixed: compact answers by default, `verbose:true` for all. |
| 13 | `browser_eval` returned null without `return` | Fixed: a single expression returns its value. |
| 14 | `browser_eval` fails on Trusted Types pages | Fixed in the extension (falls back to the debugger); checked on a page that requires Trusted Types. |
| 15 | `browser_wait_for` only saw visible text | Fixed: also `aria-label`, `title`, `placeholder`, `alt`; plus `urlContains`, `titleContains`, `networkIdle`. |
| 16 | Fixed-length waits | `browser_settle` and `networkIdle`: loaded, text quiet, no request in flight, no pending timer of up to 5 s (counted by a script the extension puts into the tabs the agent works in; timers set before it, or longer than 5 s, are not seen). Checked live. |
| 17 | Which tab a batch step runs on | Fixed: steps follow the tab opened before them, `$last`, `$N.tabId`. |
| 18 | `browser_close_tab` on a closed tab failed | Fixed: `closed:false, reason:"gone"`. |
| 19 | Smart submit | Fixed: `browser_type {send:true}` (Send button if there is one, otherwise Enter). |
| 20 | Chain action and verification | Fixed: `then:{waitFor, screenshot}`, last screenshot only in batches. |
| 21 | Variables and conditions in batches | Fixed: `set`, `ifVisible`, `retry`, `onError`. |
| 22 | Recipes | `gmail_send` checked on real Gmail (draft, chip shown, nothing sent). `instagram_dm`, `whatsapp_send`, `linkedin_message` checked against local copies of a message box (typed once, sent once); their selectors are NOT verified on the real sites (opening a thread sends read receipts). |
| 23 | Controls by accessible name (AT-SPI) | Fixed on Linux: `computer_click {name}` presses the control's accessibility action. |
| 24 | `browser_act` (goal to actions) | Built for a model YOU configure (`ZOD_DAEMON_LLM_*`; off otherwise): look, ask, do, repeat; sends/posts/pays/deletes need `allowSend`. Checked with a scripted model in Chrome; not with a real model. The blind controller pack cannot act, so it is not used. |
| 25, 26 | `shell_run` pkill note, tool contracts | Done in the tool descriptions. |
