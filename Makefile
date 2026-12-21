BINARY  := tug
PKG     := github.com/williamug/tugdb
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  := $(shell git rev-parse --short=7 HEAD 2>/dev/null)
LDFLAGS := -s -w -X $(PKG)/internal/app.Version=$(VERSION) -X $(PKG)/internal/app.Commit=$(COMMIT)

.PHONY: build release test test-integration vet fmt dev-db dev-db-down clean

build:           ## bin/tug for this computer, plus Linux runner binaries for servers
	CGO_ENABLED=0 go build -ldflags "$(LDFLAGS)" -o bin/$(BINARY) ./cmd/$(BINARY)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o bin/$(BINARY)-linux-amd64 ./cmd/$(BINARY)
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -ldflags "$(LDFLAGS)" -o bin/$(BINARY)-linux-arm64 ./cmd/$(BINARY)

release:         ## Release packages, checksums and Homebrew formula into dist/VERSION (VERSION=v1.0.0)
	scripts/release.sh $(VERSION)

test:
	go test ./...

test-integration:
	go test -tags integration -count=1 ./...

vet:
	go vet ./...
	gofmt -l . | (! grep .)

fmt:
	gofmt -w .

dev-db:
	docker compose up -d --wait

dev-db-down:
	docker compose down -v

clean:
	rm -rf bin dist

# ---- Test lab (tests/lab/README.md) ----
LAB := tests/lab/scripts/lab.sh

.PHONY: lab-up lab-seed lab-demo lab-baseline lab-connect lab-reset lab-e2e lab-oracle lab-shell lab-down

lab-up:          ## Start the lab: cPanel + MySQL sources, VPS runner, destinations, fault proxy
	$(LAB) up

lab-seed:        ## Fill both sources with hostile data (size ≈ 19 MB + 1.6 MB × SCALE)
	$(LAB) seed $(or $(SCALE),1)

lab-demo: build  ## Narrated walkthrough: plan → script migration → independent oracle
	tests/lab/scripts/demo.sh

lab-baseline:    ## Run the "20-line script" migration on the VPS (DST=dst-mariadb|dst-mysql, VIA=toxiproxy, EXTRA="mydumper flags")
	$(LAB) baseline $(or $(DST),dst-mariadb) $(or $(VIA),src-cpanel) "$(EXTRA)"

lab-oracle:      ## Compare cPanel source with a destination (PORT=13309 mariadb | 13308 mysql)
	$(LAB) oracle $(or $(PORT),13309)

lab-connect: build  ## Register the lab connections cpanel, vps-mariadb, vps-mysql
	$(LAB) connect

lab-reset:       ## Back to the start: unreadable routines on cPanel, empty destinations
	$(LAB) reset

lab-e2e: lab-connect  ## Real migration cpanel -> DST through the runner, then the oracle (DST=vps-mariadb|vps-mysql)
	$(LAB) fix-routines
	$(if $(filter vps-mysql,$(DST)),$(LAB) fix-packet)
	$(LAB) tug migrate cpanel $(or $(DST),vps-mariadb) --overwrite --definers reown --yes
	$(MAKE) lab-oracle PORT=$(if $(filter vps-mysql,$(DST)),13308,13309)

lab-shell:       ## SSH into the lab VPS
	$(LAB) shell

lab-down:        ## Stop the lab and delete its data
	$(LAB) down
