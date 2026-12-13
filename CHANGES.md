# tooling/toolmux-fixes: Toolmux (F29)

Branch `tooling/toolmux-fixes` is cut from `origin/main` at f00f6be. Commits are local only and nothing is pushed. `go test ./...` and `go vet` pass; the baseline was already all green.

## F29: MCP plumbing

**dcfb162** mcp: re-initialize expired upstream sessions, refresh catalogs on unknown tool, expose catalog version
- **Expired sessions.** If an upstream answers 404 or "session not found", Toolmux re-initializes its session once and retries the call transparently.
- **Stale catalogs.** An "unknown tool" reply from an upstream triggers a catalog re-read, at most once every 30s per connection. The scheduled check (default 180s) is unchanged.
- **Catalog version.** Responses carry `X-Toolmux-Catalog-Version`. Toolmux still advertises `listChanged=false`, because it has no downstream stream to push `notifications/tools/list_changed` on. Clients re-list when the header changes.
- **503 handling.** An upstream 503 is passed through as an ordinary unreachable error and is not treated as an auth failure. A test covers this.
- **Files:** `internal/mcp/client.go`, `internal/mcp/handler.go`, `cmd/toolmux/main.go`
- **Tests:** `internal/mcp/session_test.go` (new)

**178117a** web: serve `/mcp/` like `/mcp`
- Both paths are served directly, with no redirect, so the token and body are never re-sent.
- **Files:** `internal/web/server.go`, `internal/web/auth.go`, `deploy/Caddy.gateway`, `deploy/GATEWAY.md`
- **Tests:** `internal/web/server_test.go`

## Left / open

- **Hermes and the catalog header.** Hermes has to read the catalog-version header and re-list when it changes. Until then, grant changes still need a Hermes drain restart.
- **Disabled debugger returns 401.** This comes from pce-server's debugger MCP, which should answer 503 with `Retry-After`. Toolmux treats a 401 as "needs re-authorization".
