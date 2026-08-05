# Version is derived from the git tag — `git describe` gives v0.1.0 at the
# tag and v0.1.0-3-gabc1234 three commits later. There is no version
# constant to hand-edit; `git tag vX.Y.Z` is the single source of truth.
VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -X main.version=$(VERSION)

.PHONY: install build test vet check version clean

# Install to $GOBIN/$GOPATH/bin with the version baked in.
install:
	go install -ldflags "$(LDFLAGS)" ./cmd/nowcast

# Build a local ./nowcast binary with the version baked in.
build:
	go build -ldflags "$(LDFLAGS)" -o nowcast ./cmd/nowcast

test:
	go test ./...

vet:
	@unformatted=$$(gofmt -l .); \
	if [ -n "$$unformatted" ]; then \
		echo "gofmt -l found unformatted files:"; \
		echo "$$unformatted"; \
		exit 1; \
	fi
	go vet ./...

check: vet test

# Print the version that a build would stamp.
version:
	@echo $(VERSION)

clean:
	rm -f nowcast
