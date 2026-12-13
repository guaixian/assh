.PHONY: build test vet run clean

build:
	go build -o assh ./cmd/assh

test:
	go test ./...

vet:
	go vet ./...

run:
	go run ./cmd/assh serve

clean:
	rm -f assh assh-bin
