GOTOOLCHAIN ?= local
export GOTOOLCHAIN

IMAGE ?= foodlab-assay-control
PLATFORM ?= linux/amd64

.PHONY: build test race vet fmt check run docker docker-arm64 clean

build:
	go build ./...

test:
	go test ./... -count=1

race:
	go test -race ./... -count=1

vet:
	go vet ./...

fmt:
	gofmt -l .

check: fmt vet build test race

run:
	go run ./cmd/server

docker:
	docker build --platform $(PLATFORM) -t $(IMAGE):$(subst /,-,$(PLATFORM)) .

docker-arm64:
	$(MAKE) docker PLATFORM=linux/arm64

clean:
	rm -rf bin data
