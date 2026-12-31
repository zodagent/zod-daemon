Routines and connectors are one feature now: **Relays**.

- **A relay says everything about itself.** When it runs, which apps it uses, how the last run went, when the next one is, and what is wrong in one sentence, such as "GitHub needs reconnecting". The apps are read from its script, so the routines you already have show theirs with nothing to fill in.
- **Connected apps know who uses them.** Each lists its relays. An app that is switched off is still listed, so it can be connected again without typing its command, and removing one forgets it, with its keys.
- **In a chat**, "make a relay that…" works, and so does "routine". Zod now knows how a relay calls a connected app's tool, and `zod_status` really does report relays and connected apps.
- **Nothing to move.** Your routines, connectors, their files and the old routes keep working.
- **Runs are in order.** A run by hand and a scheduled one close together are now kept newest first.
- **For the app and MCP clients:** `GET /api/relays`, `GET /api/relays/{id}`, `POST /api/relays/op` and `POST /api/relays/apps/{id}/connect|disconnect|remove` (docs/relays-api.md); `apiLevel` is 5. The chat's tools are `relay_*`; `routine_*` is still accepted.

The Relays page itself is in the app. Checked on Linux with a real relay calling a small test app (saved, run, app switched off, connected again, removed), and in chats with a scripted model only, not a live one.
