# Hayate 疾风

A macOS download manager that finds the fastest way out of whatever network
your Mac is on: web downloads over many connections, and BitTorrent. Native UI
drawn by [MyGo](https://github.com/egoist/mygo), torrents on
[anacrolix/torrent](https://github.com/anacrolix/torrent).

![Downloads](docs/downloads.png)

## Why it's fast behind a VPN

VPNs in TUN mode (Clash, mihomo, Surge, sing-box, WireGuard) capture traffic with split routes such
as `1/8 … 128/1`, while `route get default` still names `en0`. Peers then reach
you through the VPN's server: slower, and they can't connect in.

Hayate works out where public traffic really goes, then **probes every way out**:
- each physical interface, with sockets pinned to it (`IP_BOUND_IF`), around the VPN
- the system route, through the VPN
- the system proxy

The probes use checks that need an answer from the far end: UDP tracker handshakes (BEP 15), DHT pings and
an HTTP page. A TUN stack accepts TCP connections itself, so a TCP connect time
through it means nothing. Hayate picks the path that does best, preferring a direct path that is close to it,
and moves the client when the network changes.

On a Mac behind Clash Verge in TUN mode, the Debian netinst ISO downloaded at a peak of
**76.6 MB/s** around the VPN, against 65.4 MB/s through it. Trackers that answer only through the
VPN still get their announces through it.

Web downloads race every way out too: the request goes out on each path a quarter second apart,
the first to answer leads, and the others that serve the same file join it. On this Mac a
Debian ISO from a mirror in China came at **~115 MB/s** over both interfaces, and 1 GB from
Germany at **~48 MB/s** — through the direct paths, the VPN dropped for being slower.

## Features

- **Web downloads** (http, https):
  - Up to 32 connections. A free connection takes the second half of the segment with the
    most time left, and one far slower than the rest is replaced.
  - Learns a server's connection limit when it answers 429/503 and remembers it per host.
  - Resumes after a pause, a quit or a crash. The validator is checked with `If-Range`, so a
    changed file starts over.
  - Retries with backoff and honours `Retry-After`.
  - Checksums (`sha256:…`, `md5:…`, or a bare digest).
  - Custom headers (Referer, Cookie, User-Agent).
  - Files are preallocated and marked as downloaded from the internet.
  - A queue (3 at once by default) and optional folders by file type.
  - Links that turn out to be `.torrent` files go to the torrent side.
- **Your choices per download**: connections, speed limit, checksum, headers; for torrents,
  in-order download (watch while it comes), seeding (as set, none, forever) and adding paused
  to pick files first. All of these can be changed while it runs.
- **One speed limit** shared by web and torrent downloads, applied at once.
- **From the browser**: a bookmarklet sends the page or a selected link through
  `hayate://add?url=…`. Optionally, Hayate offers to download links you copy.
- **Torrents**: magnet links, `.torrent` files and links to them
- Speed:
  - Per-torrent connection caps tuned up and down by the speed they bring (AIMD)
  - The slowest peers dropped when others wait
  - A daily public tracker list
  - DHT bootstrap resolved on the chosen path, never through fake-IP DNS
- Network page:
  - The chosen route and why
  - Every interface, VPN, fake-IP DNS, proxy and IPv6
  - Each probe's targets, answers and round trips
  - The history of routes taken
- Search: your Torznab indexers (Jackett, Prowlarr) and the Internet Archive, all at once
- Menu bar speed, Dock badge, notifications, pause/resume, file selection, seeding ratio limit
- Keeps the Mac awake while downloading, and probes the network again after sleep
- **Command line and AI agents**: the `hayate` command, and an MCP server (below)
- English and 简体中文

## Command line

The app's binary is also the `hayate` command. Link it into your PATH from **Settings → CLI & AI → Install the hayate Command**, or:

```sh
/Applications/Hayate.app/Contents/MacOS/Hayate install
```

```sh
hayate get https://cdimage.debian.org/…/debian.iso     # download, show progress, print the path
hayate get -c 16 -l 20M --checksum sha256:… URL        # 16 connections, 20 MB/s, verified
hayate add 'magnet:?xt=…' --paused                     # prints the ID
hayate files 3f2a --only 0,4-6 && hayate resume 3f2a   # choose a torrent's files
hayate set 3f2a --sequential --seed none               # watch while it comes, don't seed
hayate ls -s active          hayate info 3f2a          hayate wait 3f2a
hayate search --add 1 'big buck bunny'
hayate limit 5M 1M           hayate net                hayate settings mode=direct
cat links.txt | hayate add -
```

Commands start Hayate in the menu bar when it isn't running. IDs can be shortened to any unique prefix, read commands take `--json`, and `hayate help <command>` lists a command's flags. Exit codes: 0 ok, 1 failed, 2 usage, 3 not running, 4 no such download, 5 timed out, 130 interrupted (the download goes on in the app). `go install github.com/vaakian/hayate/cmd/hayate@latest` builds the command alone.

## AI agents

`hayate mcp` serves the [Model Context Protocol](https://modelcontextprotocol.io) on stdio, so agents can add, follow and manage downloads, choose torrent files, search, and read the network. For Claude Code:

```sh
claude mcp add --scope user hayate -- /Applications/Hayate.app/Contents/MacOS/Hayate mcp
```

Other clients take `{"mcpServers": {"hayate": {"command": "/Applications/Hayate.app/Contents/MacOS/Hayate", "args": ["mcp"]}}}`. Settings → CLI & AI copies both.

Tools: `add_downloads`, `list_downloads`, `get_download`, `wait_for_downloads`, `set_downloads_state`, `set_download_options`, `remove_downloads`, `search_torrents`, `network_status`, `get_settings`, `update_settings`.

Agents save only in your home folder or on a volume, outside `~/Library`. They can't change the download folder, and they delete downloaded files only if **Let agents delete downloaded files** is on in Settings.

Both talk to the app through `~/Library/Application Support/Hayate/hayate.sock`, open to your user only: JSON over HTTP, versioned under `/v1` (see `internal/control`).

## Install

Download the `.dmg` from [Releases](https://github.com/vaakian/hayate/releases). The app is ad-hoc signed: right-click it and choose **Open** the first time.

## Develop

```sh
go test ./...                                  # unit, loopback swarm and headless UI tests
go tool mygo vet .                             # MyGo's native-UI checks
go run .                                       # run the app
go tool mygo build -platform darwin/arm64      # build/darwin-arm64/Hayate.app
HAYATE_LIVE=1 go test -run Live -v ./internal/probe   # probe this Mac's network
HAYATE_LIVE_URL=https://… go test -run LiveWeb -v ./internal/engine   # a real web download
```
