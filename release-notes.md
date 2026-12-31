Attach files, folders, skills and agents to a message, with nothing uploaded.

- **Attachments are paths.** The app's + button asks the daemon for your computer's own file window and puts the paths on the message. The model reads what it needs from there, also when the file is outside the chat's folder. This replaces the "/api/attachments is not in the daemon's hub" error.
- **Pictures show a preview**, read from your disk by the daemon.
- **For MCP clients:** the hub has two new routes, `POST /api/workspace/pick-files` and `GET /api/workspace/picture?path=`.

Checked on Linux with a stand-in file window. A real one has not been tried on any system; the macOS and Windows builds compile and were not run.
