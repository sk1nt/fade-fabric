# The fabric's build and gate surface. `make check` is the gate; everything
# else is a piece of it, runnable on its own.
.PHONY: build install test lint check gen-docs clean

build:
	CGO_ENABLED=0 go build -o bin/fab ./cmd/fab

install:
	go install ./cmd/fab

test:
	go test ./...

lint:
	@unformatted="$$(gofmt -l cmd internal fabricfs.go)"; \
	if [ -n "$$unformatted" ]; then \
		printf 'gofmt -l lists unformatted files:\n%s\n' "$$unformatted"; \
		exit 1; \
	fi
	go vet ./...
	@if command -v shellcheck >/dev/null 2>&1; then \
		for f in probes/*.sh; do shellcheck -S warning -s sh "$$f"; done; \
		for f in benches/*.sh; do shellcheck -S warning -s bash "$$f"; done; \
	else \
		printf 'SKIP shellcheck: not installed\n'; \
	fi
	@if command -v markdownlint-cli2 >/dev/null 2>&1; then \
		markdownlint-cli2 "**/*.md"; \
	else \
		printf 'SKIP markdownlint-cli2: not installed\n'; \
	fi

check:
	bash ci/run_local.sh

gen-docs:
	bash scripts/gen_docs.sh

clean:
	rm -f bin/fab fab