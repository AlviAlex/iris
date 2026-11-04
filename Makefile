.PHONY: all build test clean run-server

all: test build

build:
	go build -o bin/iris.exe ./cmd/iris

test:
	go test -v ./...

clean:
	if exist bin rmdir /s /q bin
	if exist .iris_storage rmdir /s /q .iris_storage

run-server: build
	./bin/iris.exe serve --port 8080
