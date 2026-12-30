# Everyday tasks.

STATICCHECK := honnef.co/go/tools/cmd/staticcheck@v0.8.2
GOVULNCHECK := golang.org/x/vuln/cmd/govulncheck@v1.9.0
GORELEASER := build/tools/goreleaser

.PHONY: build image chart packages check fmt tidy vet lint test window vuln notices badges snapshot clean

## build: the program, in dist/
build:
	CGO_ENABLED=0 go build -trimpath -o dist/spoondrive ./cmd/spoondrive

## image: the container image, as spoondrive:dev
image:
	docker build -t spoondrive:dev .

## chart: the Helm chart, linted and held against the schemas of Kubernetes
chart:
	sh scripts/chart.sh

## packages: what `make snapshot` made, installed on the systems that they are for
packages:
	sh scripts/packages.sh dist

## check: everything but the sign-in window
check: fmt tidy vet lint test

fmt:
	@out=$$(gofmt -l cmd internal test); if [ -n "$$out" ]; then echo "not gofmt'ed:"; echo "$$out"; exit 1; fi

tidy:
	go mod tidy -diff

# What is only in the program for Windows is checked too, by tools that run here.
WINDOWS := env GOOS=windows CGO_ENABLED=0

vet:
	go vet ./...
	$(WINDOWS) go vet ./...

lint:
	go run $(STATICCHECK) ./...
	go run -exec "$(WINDOWS)" $(STATICCHECK) ./...
	shellcheck scripts/*.sh
	scripts/versions.sh

# On a copy in a container that is gone after: they mount folders, delete files and kill services.
# The mount goes another way as root, so it runs a second time, and so does the drive while somebody looks at its folders.
# The hostile documents take minutes with the race detector, and there is one thread in what reads them.
test:
	sh scripts/throwaway.sh
	sh scripts/throwaway.sh go test -count=1 ./internal/text
	ROOT=1 sh scripts/throwaway.sh go test -count=1 -timeout 20m ./internal/mount
	sh scripts/throwaway.sh env SPOONDRIVE_TEST_IN_VIEW=1 go test -count=1 ./internal/drive

## window: the sign-in with a real Chromium, in a container
window:
	sh scripts/window.sh

## vuln: known vulnerabilities in the code that the program reaches
vuln:
	go run $(GOVULNCHECK) ./...
	go run -exec "$(WINDOWS)" $(GOVULNCHECK) ./...

## notices: docs/THIRD_PARTY_NOTICES.md from what the program is built from
notices:
	sh scripts/third-party-notices.sh

## badges: the newest release of CHANGELOG.md in the README's badge, the guides, compose.yaml and the chart
badges:
	sh scripts/badges.sh

## snapshot: a local release build in dist/
snapshot: $(GORELEASER)
	$(GORELEASER) release --snapshot --clean --config .github/goreleaser.yaml

# The program that its project released, checked against its checksums.
$(GORELEASER):
	mkdir -p build/tools
	cd build/tools && curl -fsSLO https://github.com/goreleaser/goreleaser/releases/download/v2.19.0/goreleaser_Linux_x86_64.tar.gz \
	  -O https://github.com/goreleaser/goreleaser/releases/download/v2.19.0/checksums.txt \
	  && grep ' goreleaser_Linux_x86_64.tar.gz$$' checksums.txt | sha256sum -c && tar -xzf goreleaser_Linux_x86_64.tar.gz goreleaser

clean:
	rm -rf dist build
