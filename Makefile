.PHONY: build web test check-plugins
web:
	npm --prefix web ci --no-audit --no-fund
	npm --prefix web run build
build: web
	go build -trimpath -o bin/files .
check-plugins: web
	web/node_modules/.bin/tsc --strict --target ES2022 --module ESNext --skipLibCheck --noEmit plugins/sdk/files.d.ts plugins/apps/*/*.ts
test: check-plugins
	go test ./...
