VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X forestmdm/internal/app.Version=$(VERSION) -X forestmdm/internal/agentd.Version=$(VERSION)
AGENT_TARGETS := linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64

.PHONY: all build ui agents android android-companion site test lint run

all: ui build agents

build: ## build the server into bin/forest
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/forest ./cmd/forest

ui: ## build the web console into the server's embed directory
	cd web && pnpm install --frozen-lockfile && pnpm build
	find internal/webui/dist -mindepth 1 ! -name .gitkeep -delete
	cp -R web/dist/. internal/webui/dist/

agents: ## cross-compile the agent for every platform into bin/agents
	@mkdir -p bin/agents
	@for t in $(AGENT_TARGETS); do \
		os=$${t%/*}; arch=$${t#*/}; ext=; [ $$os = windows ] && ext=.exe; \
		echo "agent $$os/$$arch"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath -ldflags "$(LDFLAGS)" -o bin/agents/forest-agent-$$os-$$arch$$ext ./cmd/forest-agent || exit 1; \
	done

android: ## build the Android agent into bin/agents (needs a JDK 17+ and the Android SDK; see docs/platforms/android-agent.md)
	@mkdir -p bin/agents
	cd android && ./gradlew :app:assembleRelease
	cp android/app/build/outputs/apk/release/app-release.apk bin/agents/forest-agent-android.apk

android-companion: ## build the companion app for Android Enterprise devices (see docs/manage/apps.md); published through managed Google Play, not served by Forest
	@mkdir -p bin
	cd android && ./gradlew :companion:assembleRelease
	cp android/companion/build/outputs/apk/release/companion-release.apk bin/forest-companion-android.apk

site: ## build the website and the docs (docs/ as a Starlight site under /docs) into dist/site
	cd docs-site && pnpm install --frozen-lockfile && pnpm build

test: ## run all Go tests (set FOREST_TEST_DATABASE_URL to also cover PostgreSQL)
	go test ./...

lint:
	gofmt -l . && go vet ./...

run: ## run a development server on http://localhost:8080
	FOREST_DEV=1 FOREST_LOG_LEVEL=debug FOREST_AGENT_DIR=bin/agents go run ./cmd/forest serve
