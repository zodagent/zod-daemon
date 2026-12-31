# Relays: the API the app uses

A **relay** is one thing Zod does for the person: when it runs, which apps it uses, what it does. **Connected apps** are the MCP servers the daemon runs. The two engines underneath are unchanged: a relay is a routine (`workspace/routines/<id>.js`), a connected app is a connector.

Needs `apiLevel` 5 or later (in the daemon's hello answer and in `/api/daemon/status`). On an older daemon `GET /api/relays` answers 404: keep the old pages there.

All paths are the hub's, called like `/api/connectors` today.

## GET /api/relays: everything the page and the counts need

```json
{
  "ok": true,
  "relays": [{
    "id": "new-issues",
    "title": "New issues",
    "what": "send me new issues",
    "when": "daily 08:00",
    "schedule": { "mode": "weekly", "days": [0,1,2,3,4,5,6], "time": "08:00" },
    "nextRun": "2027-01-01T08:00:00+05:00",
    "on": true,
    "apps": [
      { "id": "github", "name": "GitHub", "kind": "app", "status": "connected" },
      { "id": "gmail", "name": "Gmail", "kind": "builtin", "status": "" }
    ],
    "last": { "status": "ok", "startedAt": "...", "finishedAt": "...", "result": "3 new issues" },
    "state": "ok",
    "problem": ""
  }],
  "apps": [{
    "id": "github", "name": "GitHub", "status": "connected", "error": "",
    "tools": [{ "name": "create_issue", "description": "..." }],
    "relays": ["new-issues"]
  }],
  "catalog": [{ "id": "memory", "name": "Memory", "cat": "Productivity", "desc": "...", "popular": true, "added": false }],
  "counts": { "relays": 3, "on": 2, "attention": 1, "apps": 2, "connected": 1 },
  "runtime": { "installed": true }
}
```

- `state`: `ok`, `new` (never ran), `failing` (the last run failed), `needs_app` (an app it uses is not connected), `broken` (its first line cannot be read, so it has no schedule). It says nothing about on or off: that is `on`.
- `problem`: the sentence for the card, ready to show, such as `GitHub needs reconnecting`. Empty when `state` is `ok` or `new`.
- `apps[].kind`: `app` is a connected app; `builtin` is one of Zod's own (Chrome, Web, Files, Terminal, Desktop, Gmail, WhatsApp, LinkedIn, Instagram), which is not in the Connected apps tab and has no status.
- App `status`: `connected`, `connecting`, `failed`, `disconnected`, or, only inside a relay, `missing` (this daemon does not know the app).
- `nextRun`: empty when it is off, by hand, or already done. `last` is null before the first run, and its `result` is cut at 300 characters.
- `counts.attention`: relays that are on and whose state is `failing`, `needs_app` or `broken`. "3 relays on" is `counts.on`.
- `runtime.installed` false: relays cannot run until `zod-daemon runtime install`.
- The apps are read from the relay's script, so nothing has to be filled in and old routines show theirs.

## GET /api/relays/{id}: opening one

`{ "ok": true, "relay": {as above}, "source": "// daily 08:00 — ...", "runs": [{ "id", "startedAt", "finishedAt", "status": "ok|error", "result" }] }`, newest first, at most 30. 404 when there is none.

## POST /api/relays/op

| body | does |
| --- | --- |
| `{ "op": "run", "id" }` | runs it now and answers when it has finished: `{ ok, result, error?, relay }` |
| `{ "op": "set", "id", "on": true }` | turns it on or off |
| `{ "op": "toggle", "id" }` | the other way round |
| `{ "op": "remove", "id" }` | deletes it, its history and its schedule. Its apps stay connected. |
| `{ "op": "save", "id", "source" }` or `{ "op": "save", "id", "when", "what", "script", "on"? }` | makes or replaces it. A replaced relay stays off if it was off, unless `on` is given. |

Each answers `{ ok, error?, warning?, relay? }`, with the relay as it is now. `id`: lowercase letters, digits, `-` and `_`, up to 64.

## POST /api/relays/apps/{id}/connect | disconnect | remove

`connect` takes an id from `apps` or `catalog`, or a new one with `{ name, command, args, env }`. `disconnect` keeps it in the list as `disconnected`; `remove` forgets it, with its keys.

## Keeping it fresh

A relay that is saved, switched or has run changes a file under `workspace/routines/` or `state/routines/`, so the `store` event on `/api/daemon/events` says when to read `GET /api/relays` again. An app that connects or fails sends no event: read again when the page opens and after a connect.

## Old names

`/api/schedules/op`, `/api/connectors`, `/api/connectors/catalog`, `/api/connectors/{id}/connect|disconnect`, the files and the chat's `routine_*` tools all keep working. The chat's tools are now `relay_save`, `relay_list`, `relay_run`, `relay_toggle`, `relay_remove` (same arguments): give their steps the same labels and icons.

When a chat opens the page, the `open_page` command keeps the old page names so that an older app follows it too, and adds `tab`: `{ "page": "Routines", "tab": "relays" }` or `{ "page": "Connectors", "tab": "apps" }`. Send both to the Relays page.
