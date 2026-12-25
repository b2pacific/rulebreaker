.PHONY: build ui test lint e2e bench run

build: ui
	CGO_ENABLED=0 go build -trimpath -o bin/rulebreaker ./cmd/rulebreaker

ui: ui/node_modules
	rm -rf ui/dist/assets
	cd ui && npm run build

ui/node_modules: ui/package-lock.json
	cd ui && npm ci
	touch ui/node_modules

run: build
	./bin/rulebreaker serve

# Set DATABASE_URL to an empty Postgres to test that store too, and Z3 to the
# solver if it is not on the path. The Postgres test empties its tables.
test:
	go test -race ./...
	cd ui && npm test

lint:
	golangci-lint run ./...
	cd ui && npx tsc --noEmit

e2e: build
	cd ui && npm run e2e

bench:
	go run ./bench
	go run ./bench -sizes
