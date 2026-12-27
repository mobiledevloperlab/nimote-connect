.PHONY: build connect check
CONNECT_BUILD_FLAGS ?=

build: connect

connect:
	./scripts/build.sh $(CONNECT_BUILD_FLAGS)

check:
	python3 -m unittest discover -s test -p 'test_*.py'
	go mod verify
	go test -mod=readonly ./... tailscale.com/net/portmapper
	go vet ./...

.PHONY: check-local-host
check-local-host:
	./scripts/check-local-host.sh
