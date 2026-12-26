.PHONY: build test test-web lint check check-web run frontend sync-static

# Build the SvelteKit bundle if it's missing. Without this, an empty
# web/build/ → empty cmd/picooraclaw-webui/static/ (just .gitkeep) → the
# go:embed binary serves nothing but .gitkeep at /, which silently breaks
# the UI for fresh checkouts that haven't run `npm run build`.
frontend:
	@if [ ! -f web/build/index.html ]; then \
	    echo ">>> web/build/index.html missing — running npm install + npm run build"; \
	    cd web && npm install --no-audit --no-fund && npm run build; \
	fi

build: frontend sync-static
	go build -o bin/picooraclaw-webui ./cmd/picooraclaw-webui

# Same flags as the Go job in CI.
test:
	go test -race -count=1 ./...

test-web:
	cd web && npm test

lint:
	go vet ./...

# Mirrors what CI runs. Run `make check` before pushing to catch the same
# errors locally (svelte-check has burned a string of red builds otherwise).
check: lint test check-web test-web

check-web:
	cd web && npm install --no-audit --no-fund && npm run check

run: build
	./bin/picooraclaw-webui --picooraclaw-url http://localhost:8090 --listen :3000

sync-static: frontend
	@if [ -d web/build ] && [ -n "$$(ls -A web/build 2>/dev/null | grep -v .gitkeep)" ]; then \
	    rm -rf cmd/picooraclaw-webui/static; \
	    mkdir -p cmd/picooraclaw-webui/static; \
	    cp -r web/build/* cmd/picooraclaw-webui/static/; \
	    touch cmd/picooraclaw-webui/static/.gitkeep; \
	fi
