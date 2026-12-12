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
- Root: the UI. It depends on the `Engine` interface (`app.go`), which tests fake. Each task's live stats are a signal of its own; the list follows `entries`, which only changes when tasks or their statuses do.

## Rules

- Strings go in `locales/en.json` and `locales/zh-Hans.json` (ICU MessageFormat), never concatenated sentences.
- Signals are written on the main thread only: the sampler goroutine reads the engine and `Post`s.
- Never commit screenshots that show real addresses or personal files.
- Releases: bump `version` in `mygo.json`, add a `## vX.Y.Z` section to `CHANGELOG.md`, push the tag.
