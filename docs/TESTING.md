# Dogfood checklist

Unit, integration and smoke tests never see real agent events. Before shipping a UI or WebSocket-protocol change, run `./scripts/stack.sh up`, open http://localhost:3000 and drive the real UI with these exact prompts; the wording matters for tool activation. Fix what you find instead of filing it.

| Prompt | Expect |
|---|---|
| `hi` | one assistant bubble |
| `Remember that I like Go` | collapsed tool card that expands on click; Memory drawer search `go` returns it with a score |
| `Read the file /nope/nowhere.txt` | tool card with error status |
| stop the OCI proxy, then send anything | error alert on the message |
| new session from the sidebar, ask something else | feed resets; switching back restores the old feed |
