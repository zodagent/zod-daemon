Fixes the daemon disappearing after an update or restart on Linux.

- Under systemd (the start-at-login service), `zod-daemon restart` and every self-update ended the run cleanly and started a child copy that systemd then killed with the service, so the daemon stayed down until the next login. It now exits with a failure status when it runs as its own systemd unit and lets systemd start the new program three seconds later. `zod-daemon stop` still stays stopped. (A daemon you start by hand in a terminal behaves as before.)
- Updating from 0.8.2 (or earlier) to this version is still done by the old restart path, so on a systemd install start it once afterwards if it is not back: `systemctl --user start zod-daemon`. From this version on it restarts by itself.
