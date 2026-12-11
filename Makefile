OSVC_CONTEXT =

GOCMD ?= go
GOBUILD := $(GOCMD) build
GOBUILDRACE := GORACE="halt_on_error=1" $(GOCMD) build -race
GOCLEAN := $(GOCMD) clean
# The test binaries are linked without DWARF, which stack traces do not
# need, and without cgo, whose external linker took half of the time of
# go test ./... . om builds without cgo too, but the release binaries keep
# it: without it, the users and groups om looks up (os/user) are read from
# /etc/passwd and /etc/group alone, not through nsswitch, as sssd or ldap.
# The race detector needs cgo.
GOTEST := CGO_ENABLED=0 $(GOCMD) test -ldflags=-w
GOTESTRACE := $(GOCMD) test -ldflags=-w
GOGEN := $(GOCMD) generate
GOVET := $(GOCMD) vet
GOINSTALL := $(GOCMD) install
SSHKEY ?= /root/.ssh/opensvc
SCP := scp -i $(SSHKEY)
SSH := ssh -i $(SSHKEY)

STRIP := /usr/bin/strip
MKDIR := /usr/bin/mkdir
INSTALL := /usr/bin/install
PREFIX ?= /usr

DIST := dist
OM := bin/om
OX := bin/ox
# The compliance modules are installed there from the archive of the
# collector, by om node compliance update.
COMPLIANCE_D := share/opensvc/compliance
LOCAL_HOSTNAME := $(shell hostname 2>/dev/null || echo $${HOSTNAME:-localhost})

# No target makes a file of its name: om and ox build bin/om and bin/ox, and
# an om or ox file left at the root would otherwise make them up to date.
.PHONY: all all-race build build-race deps api clean deploy dist install \
	om om-race ox ox-race test test-race test-cover testinfo restart version \
	vet om-image ox-image omx-image all-image help

all: clean vet test race build dist

all-race: clean vet test race build-race dist

build: version api om ox

build-race: version api om-race ox-race

deps:
	$(GOINSTALL) github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@latest

api:
	$(GOGEN) ./daemon/api

clean:
	$(GOCLEAN)
	$(GOCLEAN) -testcache
	rm -f $(OM) $(OX)

deploy:
	@for node in $(shell $(OM) node ls); do \
		echo "Deploying $(OM) to $$node..."; \
		TEMP_OM_FILE="/tmp/om-$(shell head /dev/urandom | tr -dc A-Za-z0-9 | head -c 10)"; \
		TEMP_OX_FILE="/tmp/ox-$(shell head /dev/urandom | tr -dc A-Za-z0-9 | head -c 10)"; \
		if [ "$$node" = "$(LOCAL_HOSTNAME)" ]; then \
			$(INSTALL) -m 755 $(OM) $(PREFIX)/$(OM); \
			$(INSTALL) -m 755 $(OX) $(PREFIX)/$(OX); \
			$(PREFIX)/$(OM) daemon restart; \
		else \
			$(SCP) "$(OM)" "$$node:$$TEMP_OM_FILE" && \
			$(SCP) "$(OX)" "$$node:$$TEMP_OX_FILE" && \
			$(SSH) "$$node" \
					"sudo install -m 755 $$TEMP_OM_FILE $(PREFIX)/$(OM) \
					&& sudo install -m 755 $$TEMP_OX_FILE $(PREFIX)/$(OX) \
					&& rm $$TEMP_OM_FILE $$TEMP_OX_FILE \
					&& $(PREFIX)/$(OM) daemon restart" || { \
				echo "Deployment failed for $$node. Aborting."; \
				exit 1; \
			}; \
		fi; \
	done
	@echo "Deployment to all nodes completed successfully."

dist:
	$(MKDIR) -p $(DIST)/bin
	$(INSTALL) -m 755 $(OM) $(DIST)/$(OM)
	$(INSTALL) -m 755 $(OX) $(DIST)/$(OX)
	$(STRIP) --strip-all $(DIST)/$(OM) $(DIST)/$(OX)
	VERSION=`git describe --tags --abbrev` && cd $(DIST) && tar czvf opensvc-$$VERSION.tar.gz $(OM) $(OX) && cd -

install:
	$(MKDIR) -p $(PREFIX)/bin
	$(MKDIR) -p $(PREFIX)/$(COMPLIANCE_D)
	$(INSTALL) -m 755 $(OM) $(PREFIX)/$(OM)
	$(INSTALL) -m 755 $(OX) $(PREFIX)/$(OX)

om:
	$(GOBUILD) -trimpath -o $(OM) ./cmd/om/

om-race:
	$(GOBUILDRACE) -o $(OM) ./cmd/om/

ox:
	$(GOBUILD) -trimpath -o $(OX) ./cmd/ox/

ox-race:
	$(GOBUILDRACE) -o $(OX) ./cmd/ox/

test-race:
	$(GOTESTRACE) -timeout 480s ./... -race

restart:
	$(PREFIX)/$(OM) daemon restart

test:
	$(GOTEST) -timeout 120s ./...

test-cover:
	$(GOTESTRACE) -timeout 480s -race -coverprofile=coverage.out ./...
	$(GOCMD) tool cover -html=coverage.out -o coverage.html

testinfo:
	TEST_LOG_LEVEL=info $(GOTEST) -timeout 120s ./...

version:
	git describe --tags --abbrev >util/version/text/VERSION

vet:
	$(GOVET) ./...

om-image:
	docker buildx build -t opensvc/om:dev -f ./docker/om/Dockerfile .

ox-image:
	docker buildx build -t opensvc/ox:dev -f ./docker/ox/Dockerfile .

omx-image:
	docker buildx build -t opensvc/omx:dev -f ./docker/omx/Dockerfile .

all-image: om-image ox-image omx-image

help:
	@echo "Available targets:"
	@echo "  api            - Generate the api code from api.yaml"
	@echo "  build          - Build om and ox"
	@echo "  dist           - Build, strip binaries and make a tarball"
	@echo "  om             - Build om"
	@echo "  ox             - Build ox"
	@echo "  install        - Install o[mx] to /usr/bin"
	@echo "  restart        - Restart the daemon"
	@echo "  deploy         - Install and restart on all nodes"
	@echo "  clean          - Clean build artifacts"
	@echo "  deps           - Update dependencies"
	@echo "  test           - Run tests"
	@echo "  test-cover     - Run tests with coverage"
	@echo "  vet            - Run go static analyzer"
	@echo "  version        - Update the version string from git status"
	@echo
	@echo "Available -race targets:"
	@echo "  build-race     - Build om and ox if race-free"
	@echo "  om-race        - Build om if race-free"
	@echo "  ox-race        - Build ox if race-free"
	@echo "  test-race      - Run tests with race detection"

