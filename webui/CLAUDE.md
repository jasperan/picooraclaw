# picooraclaw-webui (webui/)
Browser UI for picooraclaw: a Go HTTP+WebSocket bridge (`cmd/`, `internal/`) serving an embedded SvelteKit (Svelte 5) SPA (`web/`).
Go tests and lint: `go vet ./... && go test -race -count=1 ./...`.
Web tests and lint: `cd web && npm run check && npm test`.
The bridge is a stateless proxy: sessions, memory and agent state belong to picooraclaw and Oracle, so keep storage out of this repo.
Set `--secret` (`PICOORACLAW_WEBUI_SECRET`) on every replica of a multi-replica deploy; with the default random per-process key, logins break behind a load balancer.
UI or WebSocket-protocol changes also need the manual dogfood pass in `docs/TESTING.md`; unit tests never see real agent events.
