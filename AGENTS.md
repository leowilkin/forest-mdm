# Working on Forest

Read `docs/ARCHITECTURE.md` first. It is short and it is the contract.

## Commands

```
make build        # server -> bin/forest
make agents       # agent for every platform -> bin/agents
make ui           # console -> internal/webui/dist (embedded on the next build)
make test         # go test ./...
make run          # dev server on http://localhost:8080 (setup code is printed)
gofmt -l . && go vet ./...
```

## Rules

- The Go module is `forestmdm`. Go 1.27, standard library first; add a
  dependency only when it replaces a lot of careful code (protocol crypto, a
  database driver). No cgo: everything must build with `CGO_ENABLED=0`.
- New server capability = one `op.Register` call. Never add a hand-written
  REST route for something an admin does; that would leave it out of MCP.
- SQL must run on both SQLite and PostgreSQL; see "Storage rules".
- Keep channels independent: a channel talks to the core through `*app.App`
  and never imports another channel or `internal/api`.
- Tests boot the real server (`internal/api/api_test.go` shows how). Prefer
  tests that drive a protocol end to end over tests of helpers. Tests must not
  reach the network.
- Say what is true. If a platform cannot do something, the capability lists,
  guide text and docs say so plainly instead of pretending.
- No real names, email addresses, serial numbers or hostnames anywhere in
  code, tests, fixtures, docs or commit messages. Use obviously fictional
  values (`admin@example.test`, `SER-0001`).
- Never push, publish, deploy or call an external service with real data.
  Work stays on this machine unless the owner says otherwise.
- Text people read (console, guides, errors, docs) is plain and specific:
  say what to do next, not what went wrong internally.
