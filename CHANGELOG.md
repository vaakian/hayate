# Changelog

## v0.3.0

- The `hayate` command: `get` (download, show progress, print the path), `add` (links, magnets, `.torrent` files, or links on stdin), `ls`, `info`, `wait`, `pause`, `resume`, `rm`, `set`, `files`, `open`, `reveal`, `limit`, `search`, `status`, `net`, `reprobe`, `settings`. It starts Hayate in the menu bar when needed, takes ID prefixes, prints JSON on request, and its exit codes tell failures, timeouts and missing downloads apart.
- `hayate mcp`, a Model Context Protocol server with eleven tools for AI agents, with progress while waiting. Agents save only in the home folder or on a volume, and delete files only if allowed.
- A CLI & AI settings tab: install the command, copy the Claude Code command or the MCP configuration, allow agents to delete files.
- A control API on a Unix socket open to the user only.
- Torrents are added with their options at once, so a torrent added paused never starts.
- Finishing and seed limits act with no window open; one Hayate at a time per data folder.

## v0.2.0

- Web downloads (http, https) over up to 32 connections, with work stealing, slow-connection replacement, resume across quits and crashes, retries honouring `Retry-After`, checksums and custom headers.
- Web downloads race every way out (direct around a VPN, through it, through a proxy) and use every path that serves the file.
- A server's connection limit is learned from 429/503 answers and remembered per host.
- Options per download: connections, speed limit, checksum, headers; for torrents, in-order download, seeding and adding paused. They can be changed while a download runs.
- One speed limit shared by everything, applied at once without restarting the client.
- A Connections tab with a segment map and the speed of each path.
- `hayate://add?url=…` and a bookmarklet for browsers; optional offers to download copied links.
- A queue for web downloads, optional folders by type, quarantine marking, keeping the Mac awake while downloading, and probing again after sleep.

## v0.1.0

- BitTorrent downloads on a route probed for each network: around a VPN's TUN device when peers are as fast directly, through it or a proxy when not.
- Network page with the chosen route, the environment, every probe and the route history.
- Search of Torznab indexers and the Internet Archive.
- Connection tuning, slow-peer culling, public tracker list.
- Menu bar speed, notifications, English and Simplified Chinese.
