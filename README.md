# Zod Daemon

A small background program that gives Zod, and any other MCP client, tools on your computer: files, shell, the browser (through the [Zod Browser extension](https://github.com/zodagent/zod-browser-extension)), and scheduled background tasks. It exposes everything as an [MCP](https://modelcontextprotocol.io) server, so Claude Code, Cursor, Claude Desktop and others can use the same tools.

**Status: in development. There is no release yet.** The first release will be a single signed binary for Linux, macOS and Windows, installed with one command. Until then, the closest working piece is the MCP bridge in the extension repository: [`bridge/zod-browser-bridge.mjs`](https://github.com/zodagent/zod-browser-extension/tree/main/bridge).

## How it fits

- **Zod PWA**: the app, which works on its own in any modern browser (not open source yet).
- **Zod Browser extension**: the agent's hands in Chrome. Open source.
- **Zod Daemon** (this repo): tools, MCP and background tasks on your computer or server. Open source.

MIT licensed.
