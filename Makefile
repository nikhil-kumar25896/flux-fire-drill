.PHONY: build test check demo
build:
	go build -trimpath -o bin/flux-fire-drill .

test:
	go test ./...

check:
	go vet ./...
	go test -race ./...
	test -z "$$(gofmt -l .)"

demo: build
	sh demo.sh
