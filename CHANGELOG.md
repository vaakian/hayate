# Changelog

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
