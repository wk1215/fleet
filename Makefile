VERSION ?= 0.3.0
GO ?= go
BIN := bin
LDFLAGS := -s -w -X fleet/internal/version.Version=$(VERSION)

.PHONY: all build dist test fmt vet clean

all: build

build:
	@mkdir -p $(BIN)
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN)/fleet ./cmd/fleet
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN)/fleetd ./cmd/fleetd
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN)/fleet-relay ./cmd/fleet-relay
	@ls -lh $(BIN)/fleet $(BIN)/fleetd $(BIN)/fleet-relay

dist:
	@mkdir -p $(BIN)
	@for os in linux darwin windows; do \
	  for arch in amd64 arm64; do \
	    ext=""; [ "$$os" = "windows" ] && ext=".exe"; \
	    echo "building $$os/$$arch"; \
	    CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN)/fleet-$$os-$$arch$$ext ./cmd/fleet || exit 1; \
	    CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN)/fleetd-$$os-$$arch$$ext ./cmd/fleetd || exit 1; \
	    CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN)/fleet-relay-$$os-$$arch$$ext ./cmd/fleet-relay || exit 1; \
	  done; \
	done
	@ls -lh $(BIN)

test:
	$(GO) test ./...

fmt:
	gofmt -w .

vet:
	$(GO) vet ./...

clean:
	rm -rf $(BIN)
