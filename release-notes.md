Adds desktop computer use, and makes the tools quicker to use.

- `browser_batch` and `computer_batch` (many steps, one call), `browser_upload` (a file into a page without the file picker), `target` (click, type, fill by text), small answers by default (`verbose: true` for all), `then: "screenshot"`, `space: "shot"` for computer clicks, `browser_eval` without `return`, and open sessions are told when the tool list changes. `computer_pick_file` finishes an open native file dialog; browser errors now say how to carry on with the computer tools.

- New tool group `computer` (10 tools: `computer_screenshot`, `computer_screen_size`, `computer_move`, `computer_click`, `computer_drag`, `computer_mouse`, `computer_wait`, `computer_type`, `computer_key`, `computer_scroll`): the whole screen, mouse and keyboard, not just Chrome. Switch: `zod-daemon access computer on|off` or `ZOD_DAEMON_COMPUTER`; on by default on this computer only, off when the daemon is exposed.
- Linux: native `/dev/uinput` input and portal screenshots (checked on GNOME Wayland); X11 tools used when present. macOS is written but untested; Windows says it is not supported yet.

Fixes the daemon disappearing after an update or restart on Linux.

- Under systemd (the start-at-login service), `zod-daemon restart` and every self-update ended the run cleanly and started a child copy that systemd then killed with the service, so the daemon stayed down until the next login. It now exits with a failure status when it runs as its own systemd unit and lets systemd start the new program three seconds later. `zod-daemon stop` still stays stopped. (A daemon you start by hand in a terminal behaves as before.)
- Updating from 0.8.2 (or earlier) to this version is still done by the old restart path, so on a systemd install start it once afterwards if it is not back: `systemctl --user start zod-daemon`. From this version on it restarts by itself.
- The installers (`install.sh`, `install.ps1`) now register the daemon with Claude Code as `zod-browser` by themselves, so a new Claude Code session has the browser tools with nothing to type. An entry of that name that points somewhere else (an old bridge, a moved folder) is replaced; nothing else in Claude Code is touched. `ZOD_DAEMON_NO_CLAUDE=1` skips it.
