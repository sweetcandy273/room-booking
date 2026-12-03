# room-booking

REST API for booking meeting rooms. Go 1.26, Fiber v2, GORM; PostgreSQL (primary) and MySQL/MariaDB.

- Rooms: create, get, list (name, capacity).
- Bookings: book a room for a time range, list a room's bookings for a day, cancel.
- A room can never have two overlapping active bookings, even under concurrent requests. The guarantee
  lives in the database (per-room row lock, `SELECT ... FOR UPDATE`, READ COMMITTED), so it holds with
  any number of API replicas.
- Rules: 15 minutes minimum, 4 hours maximum, whole minutes, start not in the past. Times are RFC 3339 with an
  explicit offset and are always returned in UTC (`Z`). Ends are exclusive: 09:00-10:00 and 10:00-11:00 do not overlap.
- No authentication: the booker's name is sent in the request. Cancelling requires the same name
  (case-insensitive); this is a convenience check, not security.

## API

Base path `/api/v1`. JSON is snake_case. Errors are RFC 9457 `application/problem+json`
(`{"type","title","status","detail"?,"errors"?:[{"field","message"}]}`). Request bodies are limited to 64 KB.
A path `{id}` that is not a positive integer returns 400.

Request rules for everything under `/api/v1`:

- **Content-Type:** every `POST` must send `Content-Type: application/json` (`; charset=utf-8` is accepted);
  anything else, or no header, returns **415**.
- **Content-Encoding:** compressed request bodies (`gzip`, `br`, `deflate`, ...) are **not accepted** and return
  **415**; only an absent or `identity` encoding passes. (Inflating untrusted input has no size limit after
  decoding: decompression bomb.)
- **Deadline:** each request has a deadline (`REQUEST_TIMEOUT`, default 5 s). A request that runs past it, or whose
  database call hits it, returns **503** `/problems/busy` with `Retry-After: 1`, never 500.
- **Request id:** a client `X-Request-Id` is echoed (and logged) only if it matches `^[A-Za-z0-9._-]{1,64}$`;
  otherwise the server generates one.
- **Text fields:** `name` and `booker_name` must not contain control characters (including NUL, tab, newline) or
  invisible formatting characters (zero-width space/joiner, bidi overrides, soft hyphen, BOM): 422.
- **Dates:** `start_time`/`end_time` (UTC) and the listing `date` must be before the year 9999: 422.

| Method and path | Success | Errors |
|---|---|---|
| `POST /rooms` | 201 + `Location` | 400 malformed body, 409 name taken (case-insensitive), 413, 415, 422 |
| `GET /rooms?page=1&page_size=20` | 200 `{data, page:{page,page_size,total}}` | 422 bad paging (`page` 1-10000, `page_size` 1-100) |
| `GET /rooms/{id}` | 200 | 400 bad id, 404 |
| `POST /rooms/{id}/bookings` | 201 + `Location` | 400, 404 room, 409 overlap, 413, 415, 422, 503 busy (+ `Retry-After: 1`) |
| `GET /rooms/{id}/bookings?date=YYYY-MM-DD[&tz=IANA][&include_cancelled=true]` | 200 `{data, date, tz, truncated}` | 400, 404 room, 422 |
| `GET /bookings/{id}` | 200 | 400, 404 |
| `POST /bookings/{id}/cancellation` | 200 (repeat cancel also 200) | 400, 403 name mismatch, 404, 409 already ended, 413, 415, 422 |
| `GET /healthz` (outside `/api/v1`) | 204 liveness, no DB | |
| `GET /readyz` (outside `/api/v1`) | 204 when the DB answers a ping (own 1-connection pool) | 503 |

Problem `type` values: `/problems/room-name-taken`, `/problems/booking-conflict`, `/problems/booking-ended`,
`/problems/booker-mismatch`, `/problems/busy`; other errors use `about:blank`.
The day listing uses `DEFAULT_TZ` (default `Asia/Bangkok`) unless `tz` is given; the day is local midnight to
next local midnight. Cancelled bookings are hidden unless `include_cancelled=true`. A conflict response never
contains booker names or booking ids.

### Examples

```bash
BASE=http://localhost:8080/api/v1

curl -i -X POST $BASE/rooms -H 'Content-Type: application/json' \
  -d '{"name":"Alpha","capacity":10}'

curl -i -X POST $BASE/rooms/1/bookings -H 'Content-Type: application/json' \
  -d '{"booker_name":"Somchai","start_time":"2030-12-01T09:00:00+07:00","end_time":"2030-12-01T10:00:00+07:00"}'

curl "$BASE/rooms/1/bookings?date=2030-12-01"                  # Bangkok day (default)
curl "$BASE/rooms/1/bookings?date=2030-12-01&tz=UTC&include_cancelled=true"

curl -i -X POST $BASE/bookings/1/cancellation -H 'Content-Type: application/json' \
  -d '{"booker_name":"somchai"}'

curl "$BASE/rooms?page=1&page_size=20"
```

## Configuration

| Env | Default | Notes |
|---|---|---|
| `DB_DSN` | required | secret; see DSN parameters below |
| `DB_DRIVER` | `postgres` | `postgres` or `mysql` (MariaDB uses `mysql`) |
| `HTTP_ADDR` | `:8080` | |
| `DB_MAX_OPEN_CONNS` / `DB_MAX_IDLE_CONNS` | `25` / `25` | total across replicas must stay below the DB `max_connections` |
| `DB_CONN_MAX_LIFETIME` | `30m` | |
| `DEFAULT_TZ` | `Asia/Bangkok` | IANA name, validated at startup |
| `SHUTDOWN_TIMEOUT` | `10s` | graceful shutdown on SIGINT/SIGTERM |
| `REQUEST_TIMEOUT` | `5s` | deadline of every `/api/v1` request; expiry gives 503. Keep it above the 3 s lock wait |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |

### DSN parameters

PostgreSQL:
`host=... user=... password=... dbname=roombooking port=5432 sslmode=disable TimeZone=UTC`

MySQL / MariaDB:
`user:pass@tcp(host:3306)/roombooking?parseTime=true&loc=UTC&charset=utf8mb4&time_zone=%27%2B00%3A00%27`

- `TimeZone=UTC` / `time_zone='+00:00'` and `parseTime=true&loc=UTC` keep every stored and read time in UTC. Keep them.
- **Lock timeout is set in code, not in the DSN.** Each booking transaction bounds its wait for the room lock to 3 s:
  PostgreSQL `SET LOCAL lock_timeout = '3000ms'` (reverts at commit/rollback); MySQL
  `SET SESSION innodb_lock_wait_timeout = 3`, reset to the server default before the transaction ends so the value
  does not stay on the pooled connection. When the wait expires the API returns 503 with `Retry-After: 1`; normal
  contention never does. `lock_timeout=3000` in the PostgreSQL DSN is optional; do not set `innodb_lock_wait_timeout` in the MySQL DSN
  (a booking overrides it and resets it to the server default, so it never applies to bookings).
  This costs one extra statement per booking on PostgreSQL and two on MySQL.
- MySQL has no per-connection statement cache here (PrepareStmt is off), so each statement is its own round trip.
  Booking create uses 5 statements on MySQL versus 4 on PostgreSQL (BEGIN/COMMIT excluded).

### TLS to the database (L-5)

Outside a trusted local network the DB connection must be encrypted and the server verified:

- PostgreSQL: `sslmode=verify-full sslrootcert=/path/ca.pem` (not `disable`/`require`, which do not verify the host).
- MySQL / MariaDB: append `&tls=true` (or `tls=custom` with a CA registered in code; `skip-verify` is not acceptable).
- The same applies to the migration URL (`?sslmode=verify-full` for PostgreSQL, `&tls=true` for MySQL).
- Lock timeouts: the booking transaction sets its own 3 s lock wait in code (see above), so no DSN `lock_timeout`
  is required. If you still set `lock_timeout` in the PostgreSQL DSN, it only affects other statements; keep it
  at or above 3000 ms. Keep `REQUEST_TIMEOUT` above 3 s.

### Pools and readiness

The main pool is `DB_MAX_OPEN_CONNS`. `GET /readyz` pings through a **separate pool of exactly one connection**
opened at start-up, so a busy or lock-waiting main pool cannot make the probe fail and get a healthy pod removed
from rotation. Plan for `DB_MAX_OPEN_CONNS + 1` connections per replica against the database's `max_connections`.

### Logging

JSON on stdout via `slog`. GORM (SQL) logs go through the same logger: warnings, errors and statements slower than
200 ms only, with `?`/`$n` placeholders instead of bound values, so names and other request data are never logged.

## Run

```bash
docker compose up -d --wait postgres          # local DB (credentials are local-only)
make migrate-pg                               # applies migrations/postgres with golang-migrate (via Docker)
make run-pg                                   # or: make run-mysql (after make migrate-mysql)

docker compose --profile app up --build api   # API in a container (apply migrations first)
```

The app never migrates on startup; run `migrations/<driver>` as a pre-deploy step. The Docker image contains the
static binary and the `migrations/` folder (distroless, non-root, port 8080).

## Web UI

A small web UI (Thai, vanilla HTML/CSS/JS, no build step, no CDN) is embedded in the binary. After
`make run-pg` (or the Docker command below) open <http://localhost:8080/>. It lets you list/create rooms, see a
room's day as a timeline and list (optionally with cancelled bookings), book, and cancel (a dialog asks for the booker
name). It calls the same `/api/v1` endpoints from the same origin, so there is no CORS. Files live in
`internal/adapter/web/static/`; the UI responses carry a strict Content-Security-Policy (no inline script or style,
no external origins, no framing). Times are sent with an explicit offset computed from the selected zone
(fixed `Asia/Bangkok`, +07:00); client-side checks (15 min to 4 h, not in the past) are hints, the server decides.

## Deploy (hosted: Netlify + Render + Neon)

UI on Netlify (proxies `/api/*`, same origin), API on Render (Docker, `render.yaml`), PostgreSQL on Neon.
Step by step in [docs/DEPLOY.md](docs/DEPLOY.md); `make migrate-remote REMOTE_DB_URL=...` applies the schema once.

## Deploy (Kubernetes)

Plain Kustomize under `deploy/k8s` (no Helm): `base/` (Namespace, ConfigMap, Deployment x2, Service, PDB),
`overlays/{postgres,mysql}` (set `DB_DRIVER`), `migrate/{postgres,mysql}` (one-shot Job), `examples/` (Secret
placeholders and an Ingress, not part of the kustomization).

```bash
make lint-k8s                      # render everything (and kubeconform if installed)
# 1. create the Secret room-booking-db (keys DB_DSN, MIGRATE_DATABASE_URL) from examples/secret.*.example.yaml
# 2. migrate once per release, before the rollout (the app never migrates on start)
# 3. kubectl apply -k deploy/k8s/overlays/postgres   (set the real image in kustomization `images:`)
```

Probes: liveness `/healthz`, readiness `/readyz`. Graceful shutdown: `preStop` sleep 5 s, `SHUTDOWN_TIMEOUT` 10 s,
`terminationGracePeriodSeconds` 30. Pods run non-root with a read-only root filesystem, no capabilities and the
RuntimeDefault seccomp profile. Resources: requests 100m/64Mi, limits 500m/150Mi.
Connections: replicas x (`DB_MAX_OPEN_CONNS` + 1) must stay below the DB `max_connections`.

Ingress / TLS terminator duties (see `deploy/k8s/examples/ingress.example.yaml`):

- **N-1:** reject requests that carry both `Content-Length` and `Transfer-Encoding` (the app's HTTP server accepts them).
- **L-7:** send `Strict-Transport-Security` at the TLS terminator; the app speaks plain HTTP behind it.
- Rate limiting and authentication are not in the app; add them here.

Image pinning (L-6): base images in the Dockerfile and compose are still tags. Pin with
`docker buildx imagetools inspect <image:tag>` and append `@sha256:<digest>`; do the same for `migrate/migrate`.

## Tests

```bash
go test ./... -race -count=1        # unit tests: no network, SQLite in memory
make test-integration               # needs Docker: PostgreSQL 17 + MySQL 8.4

# or against databases you already have (LOCAL ONLY: the suites drop and recreate rooms and bookings):
TEST_PG_DSN='host=localhost user=roombooking password=roombooking dbname=roombooking port=5432 sslmode=disable TimeZone=UTC' \
TEST_MYSQL_DSN='roombooking:roombooking@tcp(localhost:3306)/roombooking?parseTime=true&loc=UTC&charset=utf8mb4&time_zone=%27%2B00%3A00%27' \
TEST_MARIADB_DSN='...port 3307, same parameters...' \
go test -tags=integration ./... -p 1 -race -count=1
```

An engine whose `TEST_*_DSN` is unset is skipped. The integration suites run the real SQL migrations, the repository
suites and concurrency races, and `cmd/api` boots the real app over HTTP (happy path, and 20 concurrent creates of
one slot that must give exactly one 201 and nineteen 409).

## CI

`.github/workflows/ci.yml` (GitHub Actions, push and pull request to `main`) runs: gofmt, `go vet` (with and without
`-tags integration`), `go test -race`, golangci-lint, govulncheck; integration tests against PostgreSQL 16, MySQL 8.4
and MariaDB 11 service containers (this is the first run that exercises MySQL/MariaDB); kustomize render plus
kubeconform (`make lint-k8s`); and a Docker build with hadolint. The workflow has not been executed yet. Third-party
actions are pinned to major tags; pinning to commit SHAs is a TODO.

## Known limitations

- The MySQL/MariaDB path is covered by integration tests, but they have **not been run on the development machine
  (no Docker or MySQL there)**; that path is verified by reasoning only. Run `make test-integration` (and the
  MariaDB profile) in CI before relying on it. Also unverified on MySQL: the `TIMESTAMPDIFF` CHECK in the migration
  and the in-code `SET SESSION innodb_lock_wait_timeout` set/reset around a booking.
- No authentication or rate limiting: anyone who knows a booking id and the booker name can cancel it, and booker
  names are visible in the day listing. Put rate limits at the ingress.
- Room names are matched case-insensitively but without Unicode normalization (NFC vs NFD forms differ).
- `GET /rooms` uses page/offset and a `COUNT(*)` (rooms is a small table); the day listing is capped at 1000 rows
  (`truncated: true`).
- No authentication: cancellation is authorised only by matching `booker_name` (case-insensitive), so anyone who
  knows the name can cancel that booking. A cancel token or real auth is future work.
- No `Idempotency-Key`: after a client timeout on a booking POST, a retry returns 409 if the first one succeeded;
  check the day listing.
- Docker image build, `docker compose config` and the Kubernetes manifests were not exercised against a cluster or
  Docker on the development machine (manifests only rendered with `kubectl kustomize`).
- Multi-replica behaviour was not tested; pool saturation was seen only under ~70x the NFR hot-room stress.
