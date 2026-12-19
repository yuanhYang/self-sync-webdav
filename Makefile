.PHONY: test test-race vet smoke web-install web-test web-build

# The race detector is the check that catches the accounting defects a
# concurrent-upload path can introduce. It needs cgo, so it runs as its own
# target: a machine without a C compiler can still run the ordinary suite.
test:
	cd backend && go test -count=1 ./...

test-race:
	cd backend && CGO_ENABLED=1 go test -race -count=1 ./...

vet:
	cd backend && go vet ./...

smoke:
	sh scripts/webdav-smoke.sh

web-install:
	cd frontend && npm ci

web-test:
	cd frontend && npm test

web-build:
	cd frontend && npm run build
