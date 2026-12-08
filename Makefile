# Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
#
# WSO2 LLC. licenses this file to you under the Apache License,
# Version 2.0 (the "License"); you may not use this file except
# in compliance with the License.
# You may obtain a copy of the License at
#
# http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing,
# software distributed under the License is distributed on an
# "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
# KIND, either express or implied.  See the License for the
# specific language governing permissions and limitations
# under the License.

# Entry points a contributor runs by hand.
#
# The deterministic gate is scripts/acceptance.sh and needs no credentials; it
# is what CI runs. The targets below that reach a real deployment are separated
# from it by the `smoke` build tag, so nothing here can be pulled into the
# default `go test ./...` by accident.
#
# See test/smoke/RUNNING.md for the variables the live targets read, and
# docs/guides/setup-asgardeo.md, docs/guides/setup-identity-server-7.x.md, or
# docs/guides/setup-thunder.md for how to register the application they read
# them from, per product.

GO ?= go

# golangci-lint is installed into the Go binary directory, which is not on every
# contributor's PATH. Resolve it there when the shell cannot find it, so `make
# lint` works from a plain checkout rather than only for whoever set PATH up.
GOLANGCI_LINT ?= $(shell command -v golangci-lint 2>/dev/null || \
	echo "$$($(GO) env GOPATH)/bin/golangci-lint")

SMOKE_PACKAGE := ./test/smoke/

# GoReleaser builds the release artifacts. It is pinned and run through `go run`
# rather than installed, so a contributor reproducing a release uses the same
# version CI does without adding a tool to their machine. The same version is
# pinned in .github/workflows/release.yml; move both together.
GORELEASER ?= $(GO) run github.com/goreleaser/goreleaser/v2@v2.17.1

# A file describing one deployment, sourced by the live targets when it exists.
#
# Go has no dotenv convention and this module stays lean, so nothing parses this
# file: it is an ordinary shell fragment, and `. test/smoke/.env` in your own
# shell has exactly the same effect as letting these targets read it. That is
# the point — one file, usable either way, and no dependency to make it work.
#
# Keep one per deployment and name the one you want:
#
#   make smoke-login SMOKE_ENV=test/smoke/asgardeo.env
#
# Values in the file overwrite what the calling shell already exported, so
# switching deployments does not need a fresh terminal. See test/smoke/env.example.
SMOKE_ENV ?= test/smoke/.env

# `set -a` exports every variable the file assigns, so it works whether the file
# writes `NAME=value` or the `export NAME=value` lines the registration output
# prints. Sourcing happens inside the recipe's own shell and reaches nothing else.
#
# The `case` keeps a bare filename from being looked up on PATH, which is what
# POSIX `.` does with an argument carrying no slash.
#
# Nothing here may contain a `#`. Make strips one and everything after it from a
# variable's value without knowing that it fell inside a shell quote, and the
# recipe then reaches the shell with the quote still open.
smoke_env = set -a; \
	if [ -f '$(SMOKE_ENV)' ]; then \
		echo 'reading $(SMOKE_ENV)' >&2; \
		case '$(SMOKE_ENV)' in */*) . '$(SMOKE_ENV)';; *) . './$(SMOKE_ENV)';; esac; \
	fi; \
	set +a;

# Live runs are never answered from the test cache. A cached pass would report
# a deployment as working without having contacted it, which is the one result
# a smoke target must not be able to produce. The timeout is generous because a
# human is signing in inside it.
SMOKE_FLAGS := -tags smoke -count=1 -v -timeout 30m

.DEFAULT_GOAL := help

.PHONY: help
help:
	@echo 'Deterministic, no credentials needed:'
	@echo '  make test                 Run every test in the default gate, with the race detector.'
	@echo '  make vet                  Vet the shell, including the build-tagged live runs.'
	@echo '  make lint                 Lint the shell, including the build-tagged live runs.'
	@echo '  make acceptance           Run the full architecture-proof acceptance gate.'
	@echo '  make hooks                Enable the pre-push gofmt, vet, and lint hook.'
	@echo '  make smoke-build          Compile the live runs without executing them.'
	@echo '  make release-check        Validate the release configuration.'
	@echo '  make release-snapshot     Build every release artifact into dist/, publishing nothing.'
	@echo '  make sync-skill [SKILL_COMMIT=<commit>]'
	@echo '                           Copy the choreo-cli skill from wso2/agent-skills at a pinned commit.'
	@echo ''
	@echo 'Working on one product module:'
	@echo '  make new-module NAMESPACE=<namespace>    Create modules/<namespace>, ready to build.'
	@echo '  make build-module NAMESPACE=<namespace>  Compile that module and nothing else.'
	@echo '  make test-module NAMESPACE=<namespace>   Run that one namespace, with the race detector.'
	@echo '  make install-module NAMESPACE=<namespace> [SHELL_VERSION=<version>]'
	@echo '                                           Build a shell, install the module for it, ready to run.'
	@echo '  make build                               The same as make build-shell.'
	@echo '  make build-shell [SHELL_VERSION=<version>] [CLI_NAME=<name>]'
	@echo '                                           Build a shell that can launch a module, into bin/$$CLI_NAME.'
	@echo '  make gate-module NAMESPACE=<namespace> VERSION=<version>'
	@echo '                                           Ask whether a released shell could launch it.'
	@echo ''
	@echo 'Against a real deployment (Asgardeo, Identity Server 7.x, or ThunderID):'
	@echo '  make smoke-login          Log in and broker one acquisition. Opens a browser.'
	@echo '  make smoke-login-device   The same, approved on another device. Opens no browser.'
	@echo '  make smoke-ci             Broker one acquisition the way CI does. No browser.'
	@echo '  make empirical-asgardeo   Run the two one-time experiments and print their verdicts.'
	@echo '  make empirical-thunder    The same questions against a Thunder deployment.'
	@echo ''
	@echo 'Every live target skips cleanly when no deployment is configured.'
	@echo 'They read $(SMOKE_ENV) when it exists; name another with'
	@echo 'SMOKE_ENV=<path>. Copy test/smoke/env.example to start one.'
	@echo 'See test/smoke/RUNNING.md.'

# Creates a new product module, ready to build and test with nothing edited.
#
# The namespace is the first word of every command the module will answer, so it
# is refused when it is already taken, when a shell command owns it, when it is
# the example module's reserved namespace, or when it is not something a user
# could type. See docs/guides/build-module-quickstart.md.
.PHONY: new-module
new-module:
ifndef NAMESPACE
	$(error NAMESPACE is required: make new-module NAMESPACE=mycloud)
endif
	$(GO) run ./cmd/choreo-module-new -namespace '$(NAMESPACE)'

# Compiles one module and stops there, which is the fastest way to find out
# whether an edit still builds. Every module is its own Go module inside the
# workspace, so the default gate never compiles one, and a module that stopped
# building stays quiet until somebody builds it by hand.
#
# The executable is discarded because the question here is whether the module
# compiles, not what it compiles to. Writing it would drop a binary named after
# the module into whatever directory make was run from, which for every module
# but the example one is an untracked file in the developer's next git status.
.PHONY: build-module
build-module:
ifndef NAMESPACE
	$(error NAMESPACE is required: make build-module NAMESPACE=mycloud)
endif
	$(GO) build -o /dev/null ./modules/$(NAMESPACE)/...

# Runs one module's tests, with the race detector the default gate uses. The
# workspace keeps each module out of `go test ./...`, so without this a module
# author either types the package pattern every time or, more often, stops
# running the tests at all.
.PHONY: test-module
test-module:
ifndef NAMESPACE
	$(error NAMESPACE is required: make test-module NAMESPACE=mycloud)
endif
	$(GO) test ./modules/$(NAMESPACE)/... -race -count=1

# The shell version build-shell injects, and the version install-module installs
# for, when SHELL_VERSION does not name another. The two share it so that a
# module installed by install-module is always installed for the shell that same
# run built, which is what makes the bare command work.
DEFAULT_SHELL_VERSION := 1.0.0-dev

# The command the shell is built as. Every message is written with "choreo" and
# renamed as it is rendered, so this is the only place the command is named; a
# release reads the same variable (.goreleaser.yaml). CLI_NAME=<name> builds
# another one.
CLI_NAME ?= choreo
export CLI_NAME

# Builds a shell that can actually launch a module, into bin/.
#
# An uninjected build reports 0.0.0-dev, and a module's declared shell range
# does not contain it: a prerelease sorts below its own release, so the
# ">=0.1.0" a scaffolded module declares excludes the very shell a contributor
# builds by hand. Such a shell installs a module and then refuses to launch it,
# which is the confusion this target exists to remove. The default names a
# development build in the 1.x line, which every scaffolded module's range
# contains. SHELL_VERSION names another one.
#
# This is a development build and says so in its version. It is not how a
# release is built; see .goreleaser.yaml for that.
# build is the name a contributor reaches for first. Without it, make build
# fails and an old bin/ stays on PATH unnoticed.
.PHONY: build
build: build-shell

.PHONY: build-shell
build-shell:
	@mkdir -p bin
	$(GO) build -ldflags \
		"-X github.com/wso2/wso2-cli/internal/version.shellVersion=$(or $(SHELL_VERSION),$(DEFAULT_SHELL_VERSION)) -X github.com/wso2/wso2-cli/internal/output.commandName=$(CLI_NAME)" \
		-o bin/$(CLI_NAME) ./cmd/choreo
	@echo "Built bin/$(CLI_NAME) reporting version $(or $(SHELL_VERSION),$(DEFAULT_SHELL_VERSION))."

# Installs a module from this checkout, unpublished, so its author can run it
# under the real shell before tagging anything. The module is built, packed, and
# installed by the ordinary installer from a catalog served on loopback for the
# length of the run, so what lands in the module store is a real installation
# rather than a shortcut around one. See
# docs/adr/0011-local-module-install-through-a-development-origin.md.
#
# The version is a pinned prerelease, so nothing following stable is ever
# offered it and `choreo product update` leaves it alone. `choreo product remove
# <namespace>` takes it off again. VERSION names another one, for rehearsing
# what a specific release will look like installed.
#
# The shell is built first, and the module is installed for exactly the version
# that build reports, so the two cannot drift into the refusal below. The
# protocol window is this checkout's, stated rather than assumed, and it is the
# truth because build-shell above compiled that shell from this checkout. A
# released choreo is a different shell and has to say what it speaks. A module's
# declared shell range does not contain the 0.0.0-dev an uninjected build
# reports, so a shell built the ordinary way installs a module and then refuses
# to launch it. SHELL_VERSION names another version, for a released choreo you
# intend to run instead; the install is still refused up front when that version
# could not launch the module.
.PHONY: install-module
install-module: build-shell
ifndef NAMESPACE
	$(error NAMESPACE is required: make install-module NAMESPACE=mycloud)
endif
	$(GO) run ./cmd/choreo-module-dev -namespace '$(NAMESPACE)' \
		$(if $(VERSION),-version '$(VERSION)') \
		-shell-version '$(or $(SHELL_VERSION),$(DEFAULT_SHELL_VERSION))' \
		-shell-protocols checkout \
		-shell-path ./bin/$(CLI_NAME)

# Answers the one question a tag cannot take back: whether any shell a user
# already has can launch the module about to be published. The decision is the
# module's declared protocol versions against the released shell's, so it is
# knowable before tagging and worthless after. Nothing is built and nothing is
# published. Two variables rather than one tag because NAMESPACE is already the
# word this file uses for a module, and the tool wants the two joined:
#
#   make gate-module NAMESPACE=apim VERSION=v4.5.0-rc.1
#
# See docs/reference/module-manifest.md (compatibility.protocolVersions).
.PHONY: gate-module
gate-module:
ifndef NAMESPACE
	$(error NAMESPACE is required: make gate-module NAMESPACE=mycloud VERSION=v1.2.0-rc.1)
endif
ifndef VERSION
	$(error VERSION is required: make gate-module NAMESPACE=$(NAMESPACE) VERSION=v1.2.0-rc.1)
endif
	$(GO) run ./cmd/choreo-module-release -tag '$(NAMESPACE)/$(VERSION)' -gate-only

# The race detector roughly doubles how long the acceptance package takes, and
# that package alone runs past go test's default per-binary timeout of ten
# minutes on an ordinary machine. Without a timeout named here, this target
# cannot pass: the run dies as a panic and a goroutine dump naming whichever
# test happened to be in flight when the alarm fired, which reads as a hung
# test rather than as a suite that needed longer. See #147.
#
# scripts/acceptance.sh runs without -race but still needs longer than the
# default on a loaded machine (#235), so it uses this same limit: `make
# acceptance` passes it through, and the script's fallback for a direct run
# must match the value here. The two are meant to run the same tests, so the
# limit is stated here rather than the race detector dropped.
TEST_TIMEOUT := 30m

.PHONY: test
test:
	$(GO) test ./... -race -count=1 -timeout $(TEST_TIMEOUT)

.PHONY: vet
vet:
	$(GO) vet ./...
	$(GO) vet -tags smoke $(SMOKE_PACKAGE)

# The default golangci-lint run cannot see the live runs: the tag that keeps
# them out of the default gate keeps the linter out too, so they are linted by a
# second invocation that opts into the tag.
.PHONY: lint
lint:
	$(GOLANGCI_LINT) run
	$(GOLANGCI_LINT) run --build-tags=smoke $(SMOKE_PACKAGE)...

# Points git at the checked-in hooks, so gofmt, vet, and lint run before every
# push rather than first in CI. See .githooks/pre-push.
.PHONY: hooks
hooks:
	git config core.hooksPath .githooks
	@echo 'Enabled .githooks; git push now runs gofmt, make vet, and make lint first.'

.PHONY: acceptance
acceptance:
	TEST_TIMEOUT=$(TEST_TIMEOUT) ./scripts/acceptance.sh

# Builds every release artifact into dist/ and publishes nothing. This is how a
# contributor checks a change to .goreleaser.yaml, and how the artifact names and
# checksums can be inspected without pushing a tag. A snapshot names its archives
# for the most recent tag in the checkout and reports a -snapshot version from the
# binary inside; see docs/reference/release-artifacts.md.
.PHONY: release-snapshot
release-snapshot:
	$(GORELEASER) release --snapshot --clean

# The choreo-cli skill the shell installs into coding agents is edited in
# wso2/agent-skills and copied into internal/skill/embedded from one pinned
# commit (ADR 0031). Without SKILL_COMMIT the recorded commit is copied again.
# SKILL_REPOSITORY may name a local clone that holds the commit.
# internal/skill's tests fail when the copy is edited by hand.
SKILL_COMMIT ?= $(shell sed -n 's/.*"commit": "\([0-9a-f]*\)".*/\1/p' internal/skill/embedded/source.json)
SKILL_REPOSITORY ?= https://github.com/wso2/agent-skills.git

.PHONY: sync-skill
sync-skill:
	$(GO) run ./internal/skill/sync -commit '$(SKILL_COMMIT)' -repository '$(SKILL_REPOSITORY)'
	$(GO) test -count=1 ./internal/skill/

# Checks .goreleaser.yaml without building anything.
.PHONY: release-check
release-check:
	$(GORELEASER) check

# Proves the live runs still compile against the shell they drive. The default
# gate cannot do this for them: the tag that keeps them out of it also keeps
# them from being built by it, so without this target they rot silently.
.PHONY: smoke-build
smoke-build:
	$(GO) test -tags smoke -run '^$$' $(SMOKE_PACKAGE)

# Signs a human in against the configured deployment, proves the refresh token
# reached the operating system's secure store, and brokers one acquisition on
# top of the session. Skips when no deployment is configured.
.PHONY: smoke-login
smoke-login:
	@$(smoke_env) $(GO) test $(SMOKE_FLAGS) $(SMOKE_PACKAGE) -run TestLoginSmoke

# The same deployment, logged in to without a browser. It reads exactly the
# variables smoke-login reads: nothing in the registration is specific to the
# device grant beyond enabling it on the application, and this target exists
# partly to keep that claim honest. Skips when no deployment is configured.
.PHONY: smoke-login-device
smoke-login-device:
	@$(smoke_env) $(GO) test $(SMOKE_FLAGS) $(SMOKE_PACKAGE) -run TestDeviceLoginSmoke

# Ends a real session and measures what that achieved at the issuer: whether the
# deployment advertises a revocation endpoint, whether it lets this public client
# use it, and whether the refresh token stops renewing afterwards. Prints one
# verdict line per question for recording. Skips when no deployment is
# configured. See docs/adr/0010-best-effort-revocation-on-session-end.md, which
# chose a design that survives not knowing these answers and asked for them to
# be measured.
.PHONY: smoke-logout
smoke-logout:
	@$(smoke_env) $(GO) test $(SMOKE_FLAGS) $(SMOKE_PACKAGE) -run TestLogoutSmoke

# Answers the two questions the redirect-and-narrowing research left open, and
# prints one verdict line each for recording in that document. Skips when no
# deployment is configured.
.PHONY: empirical-asgardeo
empirical-asgardeo:
	@$(smoke_env) CHOREO_EMPIRICAL=1 \
		$(GO) test $(SMOKE_FLAGS) $(SMOKE_PACKAGE) -run TestAsgardeoEmpirical

# Answers the questions that decided how the shell derives access on a
# deployment which binds tokens to a named resource, and prints one verdict line
# each for recording. Skips unless the configured deployment says it is a
# Thunder one, because the experiments are meaningless against a product that
# takes no resource indicator.
.PHONY: empirical-thunder
empirical-thunder:
	@$(smoke_env) CHOREO_EMPIRICAL=1 \
		$(GO) test $(SMOKE_FLAGS) $(SMOKE_PACKAGE) -run TestThunderEmpirical

# Brokers one acquisition the way a CI job does: inline, from a client secret
# already in this shell, with no login and no browser. Needs no human, so unlike
# smoke-login it can run unattended. The secret comes from the environment and
# from no file; RUNNING.md says which variable.
.PHONY: smoke-ci
smoke-ci:
	@$(smoke_env) $(GO) test $(SMOKE_FLAGS) $(SMOKE_PACKAGE) -run TestCISmoke
