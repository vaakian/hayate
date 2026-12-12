# Hayate 疾风

A macOS downloader that finds the fastest way out of whatever network your Mac
is on. It speaks BitTorrent today. Native UI drawn by
[MyGo](https://github.com/egoist/mygo), engine on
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

## Features

- Magnet links, `.torrent` files and links to them: paste them, drop them, or open them from the browser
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
- English and 简体中文

## Install

Download the `.dmg` from [Releases](https://github.com/vaakian/hayate/releases). The app is ad-hoc signed: right-click it and choose **Open** the first time.

## Develop

```sh
go test ./...                                  # unit, loopback swarm and headless UI tests
go tool mygo vet .                             # MyGo's native-UI checks
go run .                                       # run the app
go tool mygo build -platform darwin/arm64      # build/darwin-arm64/Hayate.app
HAYATE_LIVE=1 go test -run Live -v ./internal/probe   # probe this Mac's network
```
