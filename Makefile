# DSNs include the timezone parameters the design relies on. The lock timeout is
# applied in code inside the booking transaction (3 s), so lock_timeout /
# innodb_lock_wait_timeout in the DSN are optional. The MySQL DSNs below omit the
# latter: a DSN value would be overridden per booking and reset to the server default.
PG_DSN      ?= host=localhost user=roombooking password=roombooking dbname=roombooking port=5432 sslmode=disable TimeZone=UTC lock_timeout=3000
MYSQL_DSN   ?= roombooking:roombooking@tcp(localhost:3306)/roombooking?parseTime=true&loc=UTC&charset=utf8mb4&time_zone=%27%2B00%3A00%27
MARIADB_DSN ?= roombooking:roombooking@tcp(localhost:3307)/roombooking?parseTime=true&loc=UTC&charset=utf8mb4&time_zone=%27%2B00%3A00%27

MIGRATE_PG    = postgres://roombooking:roombooking@localhost:5432/roombooking?sslmode=disable
# multiStatements=true: the migration files hold several statements each.
MIGRATE_MYSQL = mysql://roombooking:roombooking@tcp(localhost:3306)/roombooking?multiStatements=true

.PHONY: build docker-build k8s-render lint-k8s fmt vet test test-integration bench run-pg run-mysql \
	migrate-pg migrate-mysql migrate-down-pg migrate-down-mysql migrate-remote

fmt:
	@out="$$(gofmt -l .)"; if [ -n "$$out" ]; then echo "$$out"; exit 1; fi

vet:
	go vet ./...
	go vet -tags=integration ./...

test:
	go test ./... -race -count=1

# Needs Docker. For MariaDB also: docker compose --profile mariadb up -d --wait mariadb
# and run with TEST_MARIADB_DSN="$(MARIADB_DSN)".
test-integration:
	docker compose up -d --wait postgres mysql
	TEST_PG_DSN="$(PG_DSN)" TEST_MYSQL_DSN="$(MYSQL_DSN)" \
		go test -tags=integration ./... -p 1 -race -count=1

# Save a baseline before a change, then compare: make bench > old.txt ; ... ; make bench > new.txt ; benchstat old.txt new.txt
bench:
	go test ./... -run='^$$' -bench=. -benchmem -count=6

run-pg:
	DB_DRIVER=postgres DB_DSN="$(PG_DSN)" go run ./cmd/api

run-mysql:
	DB_DRIVER=mysql DB_DSN="$(MYSQL_DSN)" go run ./cmd/api

# Versioned migrations per dialect with golang-migrate (via Docker, nothing to install).
migrate-pg:
	docker run --rm --network host -v "$$(pwd)/migrations/postgres:/m" migrate/migrate \
		-path=/m -database "$(MIGRATE_PG)" up

migrate-mysql:
	docker run --rm --network host -v "$$(pwd)/migrations/mysql:/m" migrate/migrate \
		-path=/m -database "$(MIGRATE_MYSQL)" up

# Hosted PostgreSQL (e.g. Neon). Needs psql. Usage: make migrate-remote REMOTE_DB_URL='postgres://user:pass@host/db?sslmode=require'
# Run ONCE on an empty database: 0001_init.up.sql is not idempotent and there is no version table.
migrate-remote:
	@test -n "$(REMOTE_DB_URL)" || { echo "REMOTE_DB_URL is empty (postgres://...?sslmode=require)"; exit 1; }
	psql "$(REMOTE_DB_URL)" -v ON_ERROR_STOP=1 -f migrations/postgres/0001_init.up.sql

# DESTRUCTIVE: drops all tables and data. Local databases only; never after go-live.
migrate-down-pg:
	docker run --rm --network host -v "$$(pwd)/migrations/postgres:/m" migrate/migrate \
		-path=/m -database "$(MIGRATE_PG)" down -all

# DESTRUCTIVE: drops all tables and data. Local databases only; never after go-live.
migrate-down-mysql:
	docker run --rm --network host -v "$$(pwd)/migrations/mysql:/m" migrate/migrate \
		-path=/m -database "$(MIGRATE_MYSQL)" down -all

build:
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/api ./cmd/api

IMAGE ?= room-booking:dev
docker-build:
	docker build -t $(IMAGE) .

# Render the Kubernetes manifests (kustomize built into kubectl). Migration jobs read ./migrations,
# hence the load restrictor. Nothing is applied.
K8S_DIRS = deploy/k8s/overlays/postgres deploy/k8s/overlays/mysql deploy/k8s/migrate/postgres deploy/k8s/migrate/mysql
k8s-render:
	@for d in $(K8S_DIRS); do echo "---- $$d"; kubectl kustomize --load-restrictor=LoadRestrictionsNone $$d || exit 1; done

# Render, then validate with kubeconform when installed (client-side dry-run needs a cluster).
lint-k8s:
	@for d in $(K8S_DIRS); do kubectl kustomize --load-restrictor=LoadRestrictionsNone $$d > /dev/null || exit 1; done
	@if command -v kubeconform >/dev/null; then \
		for d in $(K8S_DIRS); do kubectl kustomize --load-restrictor=LoadRestrictionsNone $$d | kubeconform -strict -summary -; done; \
		kubeconform -strict -summary deploy/k8s/examples; \
	else echo "kubeconform not installed: rendered OK, schema not validated"; fi
