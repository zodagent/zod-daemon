# Testing the Windows and macOS backends

The Windows and macOS code for the `computer_*` tools was written from the vendors' documentation and has **never been run**. Nothing here is claimed to work. If you have a machine, please run exactly this, with a build of the current `main` (`go build -o zod-daemon .`), and report each line as pass / fail with the error text.

Setup, both systems: `zod-daemon serve` (or `start`), then call the tools through `POST http://127.0.0.1:<port>/mcp` with the admin token (`zod-daemon token`), or `zod-daemon mcp` from an MCP client. Open a plain text editor window (Notepad / TextEdit) and keep it in front. Do not use a window with anything you care about: these tests click and type.

## Both systems
1. `computer_screen_size`: the size matches the main display; `session`, `screenshot`, `input` are filled in. Note the `scale`.
2. `computer_screenshot` (png, then jpeg, then `region:[0,0,300,200]`): a real picture of the desktop; a point seen in the picture is where `computer_click` lands (`space:"shot"` with the returned `shotId`).
3. `computer_move {x:200,y:200}`: the pointer moves there (check by eye; run `computer_screen_size` to see the daemon's idea of where it is).
4. `computer_click` into the text editor, then `computer_type {text:"Hello, World! 123 @#$ héllo 日本"}`: the text appears once, characters intact (Unicode too).
5. `computer_key` with `ctrl+a`, `BackSpace`, `Return`, `shift+Home`, `F5`, `alt+Tab` (does a window switch?).
6. `computer_click` right button and `double:true` (a word is selected), `computer_scroll` down 5 in a long document, `computer_drag` across text (it is selected).
7. `computer_windows`: your editor is listed with its title, `focused:true`, plausible x, y, w, h. `computer_focus {title:"<part of another window's title>"}` brings that window forward; check `computer_windows` agrees.
8. `window` guard: with another window in front, `computer_type {text:"x", window:"<editor title>"}` must refuse and name the focused window (and type nothing).
9. `computer_click {name:"<a button's visible label>", window:"<that window>"}` (for example a dialog's Cancel): the button is pressed.
10. Let it idle: after 60 s with no calls, nothing of the daemon's remains held (see the OS specifics below); the next call still works.

## Windows only
- PowerShell must be allowed to run a script: `powershell.exe -NoProfile -ExecutionPolicy Bypass -File x.ps1` works on your machine; the daemon starts one long-lived PowerShell and a temp `zod-win-*.ps1` (deleted when it stops). Report if it never answers (30 s start-up timeout).
- DPI: on a display scaled 125% or 150%, a click must land where a screenshot shows (the process is set DPI aware; coordinates are physical pixels, `scale` should be 1).
- Several monitors: only the main display is covered; say what happens.
- A program running as administrator ignores input from a non-elevated daemon: expected, not a bug.
- `computer_click {name}` uses UI Automation; try Notepad's File menu items and a Save dialog's Save button. (It cannot do a control's own default action; it clicks its centre.)
- `computer_pick_file` against an Open dialog (Notepad, File, Open): the file is chosen.

## macOS only
- First run: macOS asks for **Screen Recording** (screenshots, window titles) and **Accessibility** (mouse, keyboard, controls by name) for the program that runs the daemon (Terminal, or `zod-daemon`). Grant both, restart the daemon, and report which prompts appeared and which call triggered each.
- `osascript` JXA events: report if a click, a key or typing is silently ignored without an error.
- Retina: `scale` should be 2 for `physical`, the logical size is what `computer_screen_size` calls `width`/`height`.
- `computer_windows` needs Screen Recording to show titles (without it titles are empty).
- `computer_click {name}` uses System Events `entire contents` and can take many seconds in a large window; report the time.
- `computer_pick_file` against an Open sheet: it presses `cmd+shift+g`, types the path, Return, Return.

## What to send back
For each numbered line and each OS item: pass or fail, the exact tool call, the answer or error, and the OS version. Please also note anything that looked right in the answer but wrong on screen.
