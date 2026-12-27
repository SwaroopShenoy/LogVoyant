VERSION ?= dev

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o logvoyant .

test:
	go vet ./...
	go test ./...

package:
	sh scripts/package.sh $(VERSION)

clean:
	rm -rf dist logvoyant logvoyant.exe

.PHONY: build test package clean
