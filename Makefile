.PHONY: build build-web test test-unit test-integration test-harness verify clean run-server

build: build-web
	go build -o bin/iris-server.exe ./cmd/iris-server

build-web:
	cd web && npm install && npm run build

test:
	go test -v ./...

test-unit:
	go test -v ./internal/...

test-integration:
	go test -v ./tests/integration/...

test-harness:
	go test -v ./tests/harness/...

verify:
	powershell -ExecutionPolicy Bypass -File scripts/verify.ps1

clean:
	if exist bin rmdir /s /q bin
	if exist data rmdir /s /q data

run-server: build
	./bin/iris-server.exe
