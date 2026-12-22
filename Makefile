IMAGE ?= cf-tunnel-panel:local
PLATFORMS ?= linux/amd64,linux/arm64
OCI_ARCHIVE ?= dist/cf-tunnel-panel.oci.tar

.PHONY: lint test build-web build docker-build docker-build-multiarch

lint:
	@test -z "$$(gofmt -l cmd internal web/assets.go)" || { gofmt -l cmd internal web/assets.go; exit 1; }
	go vet ./...
	golangci-lint run ./...
	cd web && npm ci && npm run lint && npm run typecheck

test:
	go test -race -count=1 ./...

build-web:
	cd web && npm ci && npm run build

build: build-web
	mkdir -p bin
	CGO_ENABLED=0 go build -tags embedweb -trimpath -ldflags="-s -w" -o bin/cf-tunnel-panel ./cmd/server

docker-build:
	docker buildx build --load -t $(IMAGE) .

docker-build-multiarch:
	mkdir -p $(dir $(OCI_ARCHIVE))
	docker buildx build --platform $(PLATFORMS) -t $(IMAGE) --output type=oci,dest=$(OCI_ARCHIVE) .
