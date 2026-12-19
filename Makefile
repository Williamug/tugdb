BINARY  := tug
PKG     := github.com/williamug/tugdb
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X $(PKG)/internal/app.Version=$(VERSION)

.PHONY: build test test-integration vet fmt dev-db dev-db-down clean

build:
	CGO_ENABLED=0 go build -ldflags "$(LDFLAGS)" -o bin/$(BINARY) ./cmd/$(BINARY)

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
	rm -rf bin

# ---- Test lab (tests/lab/README.md) ----
LAB := tests/lab/scripts/lab.sh

.PHONY: lab-up lab-seed lab-demo lab-baseline lab-oracle lab-shell lab-down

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

lab-shell:       ## SSH into the lab VPS
	$(LAB) shell

lab-down:        ## Stop the lab and delete its data
	$(LAB) down
