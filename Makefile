.PHONY: help setup hooks-install claude-install doctor start-task check test-migrations \
        db-reset gen-oapi gen-sqlc gen-ts gen check-go check-backend lint-install lint-install-prebuilt \
        frontend-install frontend-dev backend-dev seed seed-topup frontend-build preview preview-stop check-frontend image

# `make` with no target prints help.
.DEFAULT_GOAL := help

# One version for the lint gate, so a local pass and a CI pass mean the same
# thing. .github/workflows/ci.yml installs exactly this via
# `make lint-install-prebuilt`; bump it here and CI follows. The checksum is the
# release's linux-amd64 tarball (golangci-lint-<version>-checksums.txt), so a
# version bump without it fails CI's download instead of trusting a new file.
GOLANGCI_VERSION := v2.14.0
GOLANGCI_LINUX_AMD64_SHA256 := ab90aeb7b066f92a33415b638a50fe5344bbb75a0d32ad30cc248d88f81032ab

# Where check-go writes its coverage profile, relative to backend/. Produced on
# every run rather than behind a flag: CI uploads the profile from the same job
# that runs `make check`, so a separate coverage invocation would be a second
# run of the suite and the mirror would stop being one. Gitignored.
GO_COVERAGE := coverage.out

# The development database: AFLOAT_DATABASE_PATH from the environment, else from
# .env, else .run/dev/afloat.db (gitignored), so a fresh clone runs without a
# .env. A relative path is the server's, which runs from backend/ (README).
# backend-dev, db-reset and seed all resolve it here, so they name one file.
DEV_DB_DEFAULT := $(CURDIR)/.run/dev/afloat.db
DEV_DB_PATH = path="$${AFLOAT_DATABASE_PATH:-$$(sed -n 's/^AFLOAT_DATABASE_PATH=//p' .env 2>/dev/null | tail -1)}"; \
	path="$${path:-$(DEV_DB_DEFAULT)}"; \
	case "$$path" in /*) ;; *) path="$(CURDIR)/backend/$$path" ;; esac

help:
	@echo "afloat - make targets (run 'make <target>')"
	@echo ""
	@echo "First run:"
	@echo "  setup                   fresh-clone entry point: git hooks + Claude Code hooks"
	@echo "  hooks-install           enable the pre-commit pii-guard (git hooks)"
	@echo "  claude-install          arm the Claude Code hooks + seed personal settings"
	@echo "  doctor                  report what's installed and what's missing"
	@echo ""
	@echo "Database:"
	@echo "  db-reset                delete the development database file (AFLOAT_DATABASE_PATH, else .run/dev/afloat.db); the next start recreates it"
	@echo "  seed                    seed an empty development database through a running backend-dev (demo@afloat.test / afloat-demo-pass)"
	@echo "  seed-topup              add the seeded Household's Expenses up to now (re-runs add nothing twice)"
	@echo ""
	@echo "Workflow:"
	@echo "  start-task              before new work: clean tree + GitHub access, then main fast-forwarded"
	@echo "  gen                   run every generator (contract, sqlc, TypeScript types)"
	@echo "  gen-oapi                regenerate Go server interfaces from contract/openapi.yaml"
	@echo "  gen-sqlc                regenerate typed queries from the migrations + backend/queries"
	@echo "  gen-ts                  regenerate frontend/src/api/schema.gen.ts from contract/openapi.yaml"
	@echo "  test-migrations         goose up, in-place edit and down against a throwaway SQLite file"
	@echo "  check                   pre-push gate: pass/fail per surface"
	@echo "  check-go                lint and test the Go backend"
	@echo "  check-backend           check without the frontend surface (CI's check-backend job)"
	@echo "  check-frontend          typecheck, lint, format-check, test and build the frontend"
	@echo "  image                   build the container image as afloat:local"
	@echo "  lint-install            install the pinned golangci-lint from source (the version CI uses)"
	@echo "  lint-install-prebuilt   install it as the checksummed linux-amd64 release binary (what CI runs)"
	@echo ""
	@echo "Backend:"
	@echo "  backend-dev             Go server on 16731 (PORT set by the target, the rest from .env), behind frontend-dev"
	@echo ""
	@echo "Frontend:"
	@echo "  frontend-install        npm ci in frontend/"
	@echo "  frontend-dev            Vite dev server on 16730, /api proxied to the backend on 16731"
	@echo "  frontend-build          build frontend/ and copy it into the Go binary's embed dir"
	@echo "  preview                 build the release binary and serve it on 16734, with its own data under .run/preview/"
	@echo "  preview-stop            stop that instance (a no-op when none is running)"

# ---- first run -------------------------------------------------------------
# Idempotent - safe to re-run, and worth re-running after a pull that touches
# .claude/ or .githooks/ (both need a chmod that git alone won't reapply on some
# clones). Grows backend/frontend install steps as those surfaces land.
setup: hooks-install claude-install frontend-install
	@echo "ok setup complete - run 'make doctor' to see what's still missing"

# Point git at the repo's own hooks directory and seed the local, gitignored
# .pii-patterns denylist from the template + your git identity, so the
# pre-commit pii-guard protects commits out of the box.
hooks-install:
	@git config core.hooksPath .githooks
	@chmod +x .githooks/pre-commit
	@if [ ! -f .pii-patterns ]; then \
	  cp .pii-patterns.example .pii-patterns; \
	  { git config user.name; git config user.email; } \
	    | sed 's/[][\\.^$$*+?(){}|]/\\&/g' >> .pii-patterns; \
	  echo "hooks-install: seeded .pii-patterns (gitignored) from template + git identity"; \
	fi
	@echo "ok git hooks installed (core.hooksPath=.githooks); pre-commit pii-guard active"

# The behaviour itself is committed in .claude/settings.json (portable - it
# addresses scripts via $$CLAUDE_PROJECT_DIR), so all that's left per clone is
# the executable bit and your personal settings file.
claude-install:
	@chmod +x .claude/hooks/*.sh
	@if [ ! -f .claude/settings.local.json ]; then \
	  cp .claude/settings.local.json.example .claude/settings.local.json; \
	  echo "claude-install: seeded .claude/settings.local.json (gitignored)"; \
	fi
	@if ! command -v jq >/dev/null 2>&1; then \
	  echo "! jq not found - the Claude Code hooks parse tool JSON with it and will" >&2; \
	  echo "  silently no-op until it's installed (brew install jq)." >&2; \
	fi
	@echo "ok Claude Code hooks armed (session-start, pre-push gate, agent gate, format-on-write)"

# Pre-task pre-flight: refuse on a dirty tree, verify GitHub access, then switch
# to main and fast-forward it, so new work never branches off a stale main. The
# SessionStart hook runs this only when you are already on a clean main.
start-task:
	@test -z "$$(git status --porcelain)" || { echo "FAIL working tree dirty - commit or stash first, then re-run"; exit 1; }
	@git ls-remote origin HEAD >/dev/null 2>&1 || { echo "FAIL no GitHub access - unlock the SSH key (ssh-add) or run 'gh auth login'"; exit 1; }
	@git checkout main >/dev/null 2>&1 || { echo "FAIL could not switch to main"; exit 1; }
	@git pull --ff-only >/dev/null 2>&1 || { echo "FAIL pull failed (diverged or no upstream) - resolve manually"; exit 1; }
	@echo "ok on main, up to date @ $$(git rev-parse --short HEAD)"

# Report on the parts of the environment the Makefile can't install for you.
# Versions are the ones BOOTSTRAP.md §3 pins. Never fails - a readout, not a gate.
doctor:
	@printf '%-16s' 'go';           if command -v go >/dev/null 2>&1; then \
	  v=$$(go env GOVERSION); \
	  case "$$v" in go1.27|go1.27.*) echo "$$v";; *) echo "$$v - BOOTSTRAP.md pins Go 1.27.x";; esac; \
	else echo 'MISSING (Go 1.27.x)'; fi
	@printf '%-16s' 'node';         if command -v node >/dev/null 2>&1; then \
	  v=$$(node --version); want=$$(cat .nvmrc); \
	  case "$$v" in v$$want.*) echo "$$v";; *) echo "$$v - .nvmrc pins $$want (nvm use)";; esac; \
	else echo "MISSING (Node $$(cat .nvmrc))"; fi
	@printf '%-16s' 'docker';       command -v docker >/dev/null 2>&1 && docker compose version >/dev/null 2>&1 && echo 'ok' || echo 'MISSING (only make image needs it)'
	@printf '%-16s' 'sqlite3';      command -v sqlite3 >/dev/null 2>&1 && echo 'ok' || echo 'MISSING (only make test-migrations needs it)'
	@printf '%-16s' 'golangci-lint'; command -v golangci-lint >/dev/null 2>&1 && echo 'ok' || echo 'MISSING (brew install golangci-lint)'
	@printf '%-16s' 'jq';           command -v jq     >/dev/null 2>&1 && echo 'ok'                   || echo 'MISSING (Claude Code hooks need it)'
	@printf '%-16s' 'claude';       command -v claude >/dev/null 2>&1 && echo 'ok'                   || echo 'not on PATH (install separately; the Makefile cannot)'
	@printf '%-16s' 'git hooks';    [ "$$(git config core.hooksPath)" = ".githooks" ] && echo 'armed' || echo 'NOT armed - run make hooks-install'
	@printf '%-16s' 'pii-patterns'; [ -f .pii-patterns ] && echo 'present'                           || echo 'MISSING - run make hooks-install'
	@printf '%-16s' 'claude hooks'; [ -x .claude/hooks/session-start.sh ] && echo 'executable'       || echo 'NOT executable - run make claude-install'

# ---- codegen ---------------------------------------------------------------
# The contract leads (BOOTSTRAP.md §6): these read contract/openapi.yaml and
# the migrations, never the other way round. Output is committed and never
# hand-edited; check regenerates and diffs.
gen-oapi:
	@cd backend && go tool oapi-codegen -config oapi-codegen.yaml ../contract/openapi.yaml
	@cp contract/openapi.yaml backend/internal/api/openapi.yaml
	@echo 'ok backend/internal/api/api.gen.go, backend/internal/api/openapi.yaml'

gen-sqlc:
	@cd backend && go tool sqlc generate
	@echo 'ok backend/internal/db'

# The frontend's types come from the same contract (BOOTSTRAP.md §6).
gen-ts:
	@cd frontend && npm run -s gen:api
	@echo 'ok frontend/src/api/schema.gen.ts'

gen: gen-oapi gen-sqlc gen-ts

# The migrations, applied through the goose CLI to a throwaway SQLite file:
# Up applies, the §7.1 in-place edit hazard, and Down drops what Up created.
# The schema's own behaviour (defaults, CHECKs, the soft-delete aware indexes,
# foreign keys, cascades) is Go, in backend/internal/migrations/schema_test.go,
# which `make check` runs. Needs go and the sqlite3 shell, no docker; it is not
# part of check because CI runs it as a job of its own.
test-migrations:
	@./scripts/test-migrations.sh

# ---- database --------------------------------------------------------------
# The database is one SQLite file the app owns (docs/adr/go/0006), at
# AFLOAT_DATABASE_PATH. There is nothing to start.
#
# The other half of the in-place migration policy (BOOTSTRAP.md §7.1). Editing
# an applied migration in place leaves goose silently skipping it, so the edit
# is only safe paired with throwing the database away; the boot-time schema check
# refuses to start against one that differs. This is that command. It deletes
# the file and its -wal and -shm, and the next start migrates a fresh one.
# The file is DEV_DB_PATH's (above): never the image's /data/afloat.db.
db-reset:
	@$(DEV_DB_PATH); \
	rm -f -- "$$path" "$$path-wal" "$$path-shm"; \
	echo "ok removed $$path - the next start creates and migrates a fresh one"

# The development seed (scripts/seed-dev.mjs): an invented Household with months
# of history, written through the API of a running backend-dev, so start that
# first. seed wants an empty database (db-reset, restart backend-dev); seed-topup
# fills the seeded Household up to now and adds nothing it already added. Needs
# node and the sqlite3 shell. Not the public demo's seed, which is held (#223).
seed:
	@$(DEV_DB_PATH); node scripts/seed-dev.mjs fresh --db "$$path"

seed-topup:
	@node scripts/seed-dev.mjs topup

# ---- workflow --------------------------------------------------------------
# Pre-push gate: .claude/hooks/pre-push-gate.sh runs this before every
# `git push`. .github/workflows/ci.yml mirrors it step for step, so green
# locally ~ green in CI - a surface wired into one is wired into both. check is
# check-backend plus the frontend surface, and CI runs those two halves as
# two jobs, so a new surface goes into check-backend or check-frontend, never
# into check's own recipe (which no CI job runs).
#
# A surface that does not exist yet skips; one that exists runs its real
# steps. A surface added without steps here would ship ungated, so wire it
# into one of the two halves in the same commit that creates it.

# Install the pinned linter into $(go env GOPATH)/bin, compiled from source.
# Optional locally (brew's copy is fine if it matches); CI installs the same
# version prebuilt, with lint-install-prebuilt.
lint-install:
	@go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_VERSION)
	@echo "ok golangci-lint $(GOLANGCI_VERSION) -> $$(go env GOPATH)/bin"

# The same pinned version as a release binary, checked against its pinned
# checksum: what CI uses, because compiling it from source costs ~50 s a run
# (#185 D). linux-amd64 only, which is what CI runs on.
lint-install-prebuilt:
	@v=$(GOLANGCI_VERSION); v=$${v#v}; tmp=$$(mktemp -d); \
	  curl -fsSL -o "$$tmp/gl.tgz" "https://github.com/golangci/golangci-lint/releases/download/v$$v/golangci-lint-$$v-linux-amd64.tar.gz" && \
	  echo "$(GOLANGCI_LINUX_AMD64_SHA256)  $$tmp/gl.tgz" | sha256sum -c - >/dev/null && \
	  tar -xzf "$$tmp/gl.tgz" -C "$$tmp" && \
	  mkdir -p "$$(go env GOPATH)/bin" && \
	  install -m 0755 "$$tmp/golangci-lint-$$v-linux-amd64/golangci-lint" "$$(go env GOPATH)/bin/golangci-lint"; \
	  status=$$?; rm -rf "$$tmp"; exit $$status
	@echo "ok golangci-lint $(GOLANGCI_VERSION) (prebuilt, checksum verified) -> $$(go env GOPATH)/bin"

# Lint and test for the Go backend. Kept as its own target so it can be run
# directly while working; check calls it.
# golangci-lint covers gofmt, goimports, go vet and more (docs/adr/go/0004), so
# it replaces the hand-rolled format check rather than sitting beside it. Tests
# run with -race: this is a server with a pool and shared middleware. The
# restoretiming tests (the Restore's 160,000-row measurement, slow by design) sit
# behind a build tag, so a test run never compiles them: `go vet -tags` does, so
# a change that breaks them fails here and not the next time someone measures.
check-go:
	@cd backend && \
	  if command -v golangci-lint >/dev/null 2>&1; then golangci-lint run; \
	  else echo 'golangci-lint not installed - see make doctor'; \
	       unformatted=$$(gofmt -l . | grep -v '\.gen\.go$$' || true); \
	       if [ -n "$$unformatted" ]; then echo 'FAIL gofmt:'; echo "$$unformatted"; exit 1; fi; \
	       go vet ./...; fi
	@cd backend && go build ./... && \
	  go vet -tags restoretiming ./internal/backup/ && \
	  go test -race -covermode=atomic -coverprofile=$(GO_COVERAGE) ./...

# ---- frontend --------------------------------------------------------------
# npm ci, not install: the lockfile is the dependency set, as go.sum is.
frontend-install:
	@cd frontend && npm ci --no-audit --no-fund

frontend-dev:
	@cd frontend && npm run dev

# The development Go server, behind Vite's forwarding (ADR-052 role 1). It sets
# its own port: PORT is the instance's port, so it is never taken from .env.
# Everything else comes from .env, which the binary does not read itself. With
# no .env it still runs: the database is DEV_DB_PATH's, and cookies are not
# Secure, as .env.example has it, because Vite serves plain http.
# AFLOAT_BACKUP_DIR must exist or `serve` refuses to boot, so the target makes it:
# from .env (a relative path is from backend/, where the server runs), or, with
# none set, ./backups at the repository root (gitignored). It never deletes it.
backend-dev:
	@set -a; if [ -f .env ]; then . ./.env; fi; set +a; \
	$(DEV_DB_PATH); mkdir -p "$$(dirname "$$path")"; export AFLOAT_DATABASE_PATH="$$path"; \
	export AFLOAT_COOKIE_SECURE="$${AFLOAT_COOKIE_SECURE:-false}"; \
	cd backend && mkdir -p "$${AFLOAT_BACKUP_DIR:=$(CURDIR)/backups}" && export AFLOAT_BACKUP_DIR && \
	PORT=16731 go run ./cmd/afloat

# The Go binary embeds the built frontend (BOOTSTRAP.md §8), and //go:embed
# cannot reach a parent directory, so the build is copied into the package
# that embeds it. Run before `go build` for a binary that serves the app;
# without it the binary serves the API alone. The copy is build output and
# gitignored, apart from the .gitkeep that keeps the embed pattern valid.
WEB_DIST := backend/internal/web/dist
frontend-build:
	@cd frontend && npm run -s build
	@find $(WEB_DIST) -mindepth 1 ! -name .gitkeep -exec rm -rf {} +
	@cp -R frontend/dist/. $(WEB_DIST)/
	@echo 'ok frontend built and copied into $(WEB_DIST)'

# The release build on its own port (ADR-052 role 4): what the dev loop cannot
# show - the service worker and its update prompt, the binary's CSP and
# Cache-Control, the SPA fallback - for checking a build on a phone before a
# tag. The same `go build` as the Dockerfile, minus the container.
#
# It has its own data under .run/preview/ (gitignored): the binary, afloat.db
# with its -wal and -shm, its backups/ directory (AFLOAT_BACKUP_DIR), the pid file
# and the log. It never reads .env and never
# opens the development database. The data persists between runs; clear it by
# hand (delete the .run/preview directory). After an in-place baseline migration
# edit (BOOTSTRAP.md 7.1) the boot-time schema check refuses to start against the
# old file, so clear that directory then. A fresh database needs founding to
# sign in, hence AFLOAT_FOUNDING_DISABLED=false; AFLOAT_COOKIE_SECURE=false because it is
# plain-http localhost. The environment is cleared, so nothing else in the shell
# leaks in.
PREVIEW_PORT := 16734
PREVIEW_DIR  := $(CURDIR)/.run/preview
PREVIEW_BIN  := $(PREVIEW_DIR)/afloat
PREVIEW_LOG  := $(PREVIEW_DIR)/preview.log
PREVIEW_PID  := $(PREVIEW_DIR)/preview.pid

# Shell helpers for the pid file, used inside recipes (each recipe line is its
# own shell, so the functions are defined on the lines that call them).
#   kill_tree PID SIGNAL  signal PID's descendants first, then PID
#   pid_alive FILE CMD    FILE names a live process whose command line contains
#                         CMD; a recycled pid (a different program) reads as stale
SHELL_PID_FUNCS := \
  kill_tree() { for c in $$(pgrep -P "$$1" 2>/dev/null); do kill_tree "$$c" "$$2"; done; kill "$$2" "$$1" 2>/dev/null || true; }; \
  pid_alive() { p=$$(cat "$$1" 2>/dev/null); [ -n "$$p" ] && kill -0 "$$p" 2>/dev/null && ps -p "$$p" -o command= 2>/dev/null | grep -q -- "$$2"; }

preview: preview-stop frontend-build
	@if curl -s -o /dev/null --max-time 2 http://localhost:$(PREVIEW_PORT)/ 2>/dev/null; then \
	  echo "FAIL :$(PREVIEW_PORT) is already served by a process this clone did not start (no live $(PREVIEW_PID)) - stop it" >&2; exit 1; \
	fi
	@mkdir -p "$(PREVIEW_DIR)"
	@cd backend && go build -trimpath -ldflags "-s -w" -o "$(PREVIEW_BIN)" ./cmd/afloat
	@mkdir -p "$(PREVIEW_DIR)/backups"
	@( cd "$(PREVIEW_DIR)" && exec env -i PATH="$$PATH" PORT=$(PREVIEW_PORT) AFLOAT_DATABASE_PATH="$(PREVIEW_DIR)/afloat.db" \
	   AFLOAT_BACKUP_DIR="$(PREVIEW_DIR)/backups" AFLOAT_AUTO_MIGRATE=true AFLOAT_FOUNDING_DISABLED=false AFLOAT_COOKIE_SECURE=false \
	   nohup "$(PREVIEW_BIN)" ) > "$(PREVIEW_LOG)" 2>&1 < /dev/null & echo $$! > "$(PREVIEW_PID)"
	@$(SHELL_PID_FUNCS); \
	for i in $$(seq 1 100); do \
	  pid_alive "$(PREVIEW_PID)" '.run/preview/afloat' || break; \
	  curl -fsS http://localhost:$(PREVIEW_PORT)/api/health >/dev/null 2>&1 && { echo "preview: http://localhost:$(PREVIEW_PORT) (log: $(PREVIEW_LOG))"; exit 0; }; \
	  sleep 0.1; \
	done; \
	echo "FAIL preview failed to start (died or timed out) - tail of $(PREVIEW_LOG):" >&2; \
	tail -n 20 "$(PREVIEW_LOG)" >&2; \
	exit 1

preview-stop:
	@$(SHELL_PID_FUNCS); \
	if pid_alive "$(PREVIEW_PID)" '.run/preview/afloat'; then \
	  p=$$(cat "$(PREVIEW_PID)"); \
	  kill_tree "$$p" -TERM; \
	  for i in $$(seq 1 50); do kill -0 "$$p" 2>/dev/null || break; sleep 0.1; done; \
	  kill -0 "$$p" 2>/dev/null && kill_tree "$$p" -KILL; \
	fi; \
	rm -f "$(PREVIEW_PID)"; \
	echo "preview: stopped"

# Typecheck, lint, formatting and the Vitest suite, with coverage (CI uploads
# frontend/coverage/lcov.info from the same run, as it does Go's profile).
check-frontend:
	@if [ ! -d frontend/node_modules ]; then \
	  echo 'FAIL frontend/node_modules is missing - run make frontend-install'; exit 1; fi
	@cd frontend && npm run -s typecheck && npm run -s lint && npm run -s format:check && npm run -s test:coverage
	@# The production build too: tests never run vite or the PWA plugin, so a
	@# bump that breaks them would otherwise stay green until someone ships.
	@cd frontend && npm run -s build -- --logLevel warn

# A step of check keeps its output in a temporary file, $$log, and says nothing of
# it while it passes. KEEP_LOG makes the file and has the shell take it away
# however the recipe ends.
KEEP_LOG = log=$$(mktemp) || exit 1; trap 'rm -f "$$log"' EXIT; trap 'exit 130' HUP INT TERM

# What a failed step says after its FAIL line: the lines go test, the type checker
# and vitest mark a failure with, which can sit far above the end (a failing Go
# package is followed by every later one), and then the last 60 lines.
SHOW_FAILURE = { grep -aE '^[[:space:]]*(--- FAIL|FAIL|×)|^panic:|_test\.go:[0-9]+:|error TS[0-9]+' "$$log" | head -n 40; \
	echo '--- the last 60 lines:'; tail -n 60 "$$log"; }

# The backend half of check, one line per surface: CI runs it as its own job
# beside check-frontend (#185 C), so the two halves cost the longer of the two
# rather than their sum. The generated-code check covers the frontend's
# schema.gen.ts too, so this half needs frontend/node_modules as well.
check-backend:
	@$(KEEP_LOG); fail=0; \
	printf '%-32s' 'generated code'; \
	if [ ! -e backend/go.mod ]; then echo '- skipped (not scaffolded yet)'; \
	elif ./scripts/check-generated.sh >"$$log" 2>&1; then echo 'in sync'; \
	else echo 'FAIL - see: ./scripts/check-generated.sh'; $(SHOW_FAILURE); fail=1; fi; \
	printf '%-32s' 'backend/go.mod'; \
	if [ ! -e backend/go.mod ]; then echo '- skipped (not scaffolded yet)'; \
	elif $(MAKE) --no-print-directory check-go >"$$log" 2>&1; then echo 'ok'; \
	else echo 'FAIL - see: make check-go'; $(SHOW_FAILURE); fail=1; fi; \
	printf '%-32s' 'env var docs'; \
	if ./scripts/check-env-docs.sh >"$$log" 2>&1; then echo 'in sync'; \
	else echo 'FAIL - see: ./scripts/check-env-docs.sh'; $(SHOW_FAILURE); fail=1; fi; \
	exit $$fail

check:
	@$(KEEP_LOG); fail=0; \
	$(MAKE) --no-print-directory check-backend || fail=1; \
	printf '%-32s' 'frontend/package.json'; \
	if [ ! -e frontend/package.json ]; then echo '- skipped (not scaffolded yet)'; \
	elif $(MAKE) --no-print-directory check-frontend >"$$log" 2>&1; then echo 'ok'; \
	else echo 'FAIL - see: make check-frontend'; $(SHOW_FAILURE); fail=1; fi; \
	if [ $$fail -eq 0 ]; then echo 'all green'; else echo 'FAILED - wire the surface(s) above into check'; exit 1; fi

# The container image (BOOTSTRAP.md 14.4), tagged afloat:local, which the operator
# compose reads with AFLOAT_IMAGE=afloat:local. Needs docker; not in `make check`.
image:
	docker build -t afloat:local --build-arg VERSION=dev .
