VERSION ?= 0.0.0
BINARY := dist/lak
LDFLAGS := -s -w -X github.com/vaduc079/local-agent-kit/internal/app.Version=$(VERSION)
MAX_BINARY_BYTES := 12582912

.PHONY: build test vet fmt fmt-check deps-check size-check check install clean

build:
	@mkdir -p $(dir $(BINARY))
	go build -trimpath -ldflags="$(LDFLAGS)" -o $(BINARY) ./cmd/lak

test:
	go test -race -count=1 ./...

vet:
	go vet ./...

fmt:
	gofmt -s -w .

fmt-check:
	@unformatted=$$(gofmt -s -l .); \
	if [ -n "$$unformatted" ]; then \
		echo "Unformatted Go files (run 'make fmt'):"; \
		echo "$$unformatted"; \
		exit 1; \
	fi

deps-check:
	@count=$$(go list -m all | wc -l | tr -d ' '); \
	if [ "$$count" -ne 1 ]; then \
		echo "Expected zero third-party Go dependencies, found:"; \
		go list -m all; \
		exit 1; \
	fi

size-check: build
	@size=$$(wc -c < $(BINARY) | tr -d ' '); \
	echo "$(BINARY): $$size bytes (limit $(MAX_BINARY_BYTES) bytes)"; \
	if [ "$$size" -gt "$(MAX_BINARY_BYTES)" ]; then \
		echo "ERROR: binary size $$size exceeds 12 MiB limit ($(MAX_BINARY_BYTES))"; \
		exit 1; \
	fi

check: fmt-check deps-check vet test build size-check

install: build
	mkdir -p ~/.local/bin
	ln -sf "$(CURDIR)/$(BINARY)" ~/.local/bin/lak

clean:
	rm -rf dist bin coverage.out
