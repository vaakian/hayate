# AGENTS.md

Hayate is a macOS downloader in Go with MyGo's native UI (`github.com/egoist/mygo/ui`, no web view). The MyGo CLI is pinned as a tool: `go tool mygo …`. Read the pinned source before using an API (`go list -m -f '{{.Dir}}' github.com/egoist/mygo`).

## Commands

```sh
go build ./... && go vet ./... && go tool mygo vet . && gofmt -l .
go test -race ./...
go tool mygo generate          # after editing locales/*.json
go tool mygo i18n check
go tool mygo build -platform darwin/arm64
go build -tags e2e -o /tmp/hayate-e2e . && HOME=/tmp/h MYGO_AUTOMATION=/tmp/h.sock /tmp/hayate-e2e   # drive with mygo-automation
```

## Layout

- `internal/netenv`: the network snapshot (`Env`), and `Path`, a way out: bound to an interface (`IP_BOUND_IF`), the system route, or a proxy. Parsers of `route`, `netstat` and `scutil` output are pure and tested against captured output.
- `internal/probe`: checks paths against UDP trackers, DHT routers and HTTP, needing an answer from the far end (a TUN stack accepts TCP itself). `Decide` is pure.
- `internal/engine`: the torrent engine on anacrolix/torrent. Its TCP is its own (`DisableTCP`, then `AddListener`/`AddDialer` on the peer path), as anacrolix's TCP sockets can't be bound. The client is rebuilt when the decision's `Key` changes.
- `internal/search`: Torznab and the Internet Archive.
- `internal/httpdl`: web downloads over many connections and paths.
- `internal/control`: the API the app serves on `hayate.sock` (wire types of its own, snake_case), and its client. `controltest` has a fake engine.
- `internal/cli`: the `hayate` command; `main` dispatches to it before starting the UI. `internal/mcp`: the MCP server behind `hayate mcp`, a hand-rolled JSON-RPC over stdio on the control client. `cmd/hayate`: the command alone.
- Root: the UI. It depends on the `Engine` interface (`app.go`), which tests fake. Each task's live stats are a signal of its own; the list follows `entries`, which only changes when tasks or their statuses do.

## Rules

- Strings go in `locales/en.json` and `locales/zh-Hans.json` (ICU MessageFormat), never concatenated sentences.
- Signals are written on the main thread only: the sampler goroutine reads the engine and `Post`s.
- Never commit screenshots that show real addresses or personal files.
- New engine abilities the command line or agents need go through `internal/control` first; agents get no more than the user would want unattended (no download folder changes, no deleting without the setting).
- Releases: bump `version` in `mygo.json`, add a `## vX.Y.Z` section to `CHANGELOG.md`, push the tag.
