# Release notes: room-booking 0.1.0

## What's new
- Meeting-room REST API (Go 1.26, Fiber v2, GORM): rooms (create, get, list) and bookings (create, day list, cancel).
- No two active bookings overlap in one room, even under concurrent requests: per-room row lock (`SELECT ... FOR UPDATE`, READ COMMITTED) in the database, so it holds for any number of replicas.
- Rules: 15 min to 4 h, whole minutes, no bookings in the past, ends exclusive, times in UTC; day listing in `DEFAULT_TZ` (Asia/Bangkok) or `tz`.
- PostgreSQL primary; MySQL/MariaDB supported by portable SQL and per-dialect migrations.
- Delivery: Dockerfile (distroless, non-root), docker-compose (ports on 127.0.0.1), Kustomize manifests (`deploy/k8s`), migration Jobs, Makefile targets (`build`, `docker-build`, `k8s-render`, `lint-k8s`).

## API changes
Base `/api/v1`, errors RFC 9457. All new:
- `POST /rooms`, `GET /rooms`, `GET /rooms/{id}`
- `POST /rooms/{id}/bookings`, `GET /rooms/{id}/bookings?date=&tz=&include_cancelled=`
- `GET /bookings/{id}`, `POST /bookings/{id}/cancellation`
- `GET /healthz` (liveness, no DB), `GET /readyz` (DB ping on a separate 1-connection pool)
- Every POST requires `Content-Type: application/json` (else 415); compressed bodies 415; body limit 64 KB; deadline `REQUEST_TIMEOUT` gives 503 + `Retry-After: 1`.

## Config changes
| Env | Default | Where in K8s |
|---|---|---|
| `DB_DSN` | required | Secret `room-booking-db` |
| `DB_DRIVER` | `postgres` | ConfigMap (overlay sets `mysql`) |
| `HTTP_ADDR` | `:8080` | ConfigMap |
| `DEFAULT_TZ` | `Asia/Bangkok` | ConfigMap |
| `REQUEST_TIMEOUT` | `5s` | ConfigMap |
| `SHUTDOWN_TIMEOUT` | `10s` | ConfigMap |
| `DB_MAX_OPEN_CONNS` / `DB_MAX_IDLE_CONNS` | `25` / `25` | ConfigMap |
| `DB_CONN_MAX_LIFETIME` | `30m` | ConfigMap |
| `LOG_LEVEL` | `info` | ConfigMap |
| `GOMEMLIMIT` (runtime) | `110MiB` | ConfigMap |
Secret also holds `MIGRATE_DATABASE_URL` (golang-migrate URL, used only by the migration Job). See `.env.example`.
TLS to the DB (L-5): PostgreSQL `sslmode=verify-full`, MySQL `tls=true`.

## Migrations
- `migrations/{postgres,mysql}/0001_init.{up,down}.sql`: creates `rooms`, `bookings` and indexes (no destructive up).
- Run once per release before rollout: `deploy/k8s/migrate/<dialect>` Job (golang-migrate `up` only). The app never migrates on start.
- Rollback: `down` drops all tables and data; manual, never after go-live. Deployment rollback: `kubectl rollout undo` (schema is forward-compatible at 0001).
- Risk: first release, empty schema; low. MySQL migration (incl. `TIMESTAMPDIFF` CHECK) not yet run on a live engine.

## Deploy checklist
1. Build and push the image; set it (prefer digest) in `deploy/k8s/base/kustomization.yaml` `images:`.
2. Pin base images by digest (L-6, see TODOs in Dockerfile/compose/migrate Job).
3. Create Secret `room-booking-db` (from `deploy/k8s/examples/secret.*.example.yaml`, real values, TLS DSN) in namespace `room-booking`.
4. Run the migration Job for your dialect; wait for completion.
5. `kubectl apply -k deploy/k8s/overlays/<dialect>`; watch `kubectl rollout status deploy/room-booking`.
6. Configure Ingress per `examples/ingress.example.yaml`: TLS, HSTS (L-7), reject requests with both Content-Length and Transfer-Encoding (N-1), rate limits.
7. Check DB `max_connections` >= replicas x 26.
8. Smoke test: `/healthz`, `/readyz`, create room, book, conflict 409.
9. Rollback: `kubectl rollout undo deploy/room-booking`; schema rollback only by explicit human decision.

## Known limitations
- No authentication or rate limiting; cancellation is by matching booker name (case-insensitive), so anyone knowing id and name can cancel; names visible in day listing.
- MySQL/MariaDB path not verified on a live engine (no Docker in QA); expect 5 statements per booking create there.
- Multiple replicas not tested (AC-5.7 multi-replica half).
- Pool saturation observed only under ~70x the NFR hot-room stress (50 closed-loop writers on one room); latency and errors stayed within budget.
- No `Idempotency-Key`; Unicode normalisation not applied to room names; day listing capped at 1000 rows.
- Images still referenced by tags (L-6); `docker build`, `docker compose config`, hadolint, kubeconform and cluster apply not run (tools unavailable here).
- Audit info items N-2..N-4 are fixed in code (verified 2026-11-24): `context.Canceled` and `DeadlineExceeded` map to 503 (internal/adapter/http/errors.go), ErrorHandler logs carry `request_id`, zone cache capped at 1024 (internal/usecase/booking/service.go).
- preStop `sleep` needs Kubernetes >= 1.30.

## Verification evidence (Gate 5, delivery)
- `go build ./...`, `go vet ./...`: OK. `go test ./... -race -count=1`: 10 packages ok.
- `kubectl kustomize` (built-in) renders overlays/postgres, overlays/mysql, migrate/postgres, migrate/mysql; `kubectl apply --dry-run=client` accepts all, plus Ingress and Secret examples.
- QA (04-test-report.md loop 2): PASS on PostgreSQL and SQLite; RSS max ~38-40 MB, p95 <= 11 ms mixed load; MySQL not run.
- Security audit round 2: all loop-1 findings closed; govulncheck clean.
