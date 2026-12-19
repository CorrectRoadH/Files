.PHONY: build web test
web:
	npm --prefix web ci --no-audit --no-fund
	npm --prefix web run build
build: web
	go build -trimpath -o bin/files .
test: web
	go test ./...
