# Design: room-booking

## Overview
A Fiber v2 + GORM REST service in the go-clean-arch layout (new repo, module `example.com/roombooking`, Go 1.26.5), mirroring `~/.claude/skills/go-clean-arch/example/`. Two features: `room` and `booking`.
The no-overlap rule is enforced in one database transaction that works the same way on PostgreSQL and MySQL/InnoDB: lock the room row (`SELECT ... FOR UPDATE`), check for overlap, insert. The isolation level is set to READ COMMITTED on both databases. Because the lock lives in the database, the guarantee holds with any number of API replicas.
Room-name uniqueness uses a normalized `name_key` column with a unique index, so the database settles concurrent duplicates.
All instants are stored in UTC. The API accepts RFC 3339 times with an explicit offset and always returns `Z` times. "now" comes from an injected clock.
Why: this is the simplest strategy that behaves identically on both dialects and can be tested the same way on both, and it adds no dependency beyond the stack in the Conventions.

## Fit with existing code
- The repo is empty apart from `go.mod` and `internal/testutil/` (query counter and goroutine leak check), which are kept as they are. One helper file is added: `internal/testutil/migrate.go`.
- Layers and paths follow the 00-brief Conventions and CA rules exactly. No new architecture.
- Conventions mirrored from the example:
  - strict `decodeJSON` (unknown fields and trailing data rejected)
  - `Problem` (RFC 9457) and a single `ErrorHandler`
  - `domain.ValidationError` and sentinel errors
  - `database.Open` with `TranslateError`, `SkipDefaultTransaction` and `PrepareStmt`
  - `AutoMigrateForTests` for SQLite
  - integration suite behind `//go:build integration`
  - docker-compose, Makefile, golang-migrate (run through Docker)
- Intentional deviations from the example, each justified:
  1. A path id that is not a positive integer returns **400**. The example returns 404. This resolves AC-2.3, because our ids are numeric (BIGINT).
  2. The rooms list uses page/page_size/total (OFFSET plus COUNT) instead of a keyset cursor, because AC-3.1 requires `total`. This is allowed by DB-03 because `rooms` is a small, bounded table.
  3. `gormrepo` imports `github.com/jackc/pgx/v5/pgconn` and `github.com/go-sql-driver/mysql` **only for their error types**, to classify deadlocks and lock timeouts (CA-08: the repository maps storage errors). Opening drivers still happens only in `infrastructure/database`.

### Packages and files

| Layer | Path | New files |
|---|---|---|
| Domain (CA-01) | `internal/domain/` | `errors.go`, `room.go`, `booking.go`, `day.go`, tests `room_test.go`, `booking_test.go`, `day_test.go` |
| Use case (CA-02/03) | `internal/usecase/room/` | `port.go` (Repository, inputs/outputs, limits), `service.go`, `service_test.go` |
| Use case | `internal/usecase/booking/` | `port.go` (Repository, inputs), `service.go`, `service_test.go` |
| HTTP adapter (CA-07/10/11) | `internal/adapter/http/` | `errors.go` (Problem, ErrorHandler), `request.go` (decodeJSON, parseID, query helpers, list wrapper), `room_dto.go`, `room_handler.go`, `room_handler_test.go`, `booking_dto.go`, `booking_handler.go`, `booking_handler_test.go`, `errors_test.go` |
| Persistence adapter (CA-08/09) | `internal/adapter/repository/gormrepo/` | `models.go`, `room_repo.go`, `booking_repo.go`, `tx.go` (tx options per dialect, retry, error classification), tests `room_repo_test.go`, `booking_repo_test.go`, `tx_test.go`, `integration_test.go` (tag), `concurrency_integration_test.go` (tag) |
| Infrastructure (CA-14) | `internal/infrastructure/config/config.go`, `internal/infrastructure/database/database.go`, `internal/infrastructure/server/server.go` (+ `config_test.go`) | |
| Composition root (CA-05/15) | `cmd/api/main.go` (`run` and `buildApp`), `cmd/api/api_integration_test.go` (tag) | |
| Test helpers | `internal/testutil/migrate.go` (`ApplyMigrations(tb, db, dir)`: reads `*.up.sql`, splits on `;` at line end, runs each statement) | |
| Migrations (DB-19) | `migrations/postgres/0001_init.{up,down}.sql`, `migrations/mysql/0001_init.{up,down}.sql` | |
| Ops | `docker-compose.yml`, `Makefile`, `Dockerfile`, `.dockerignore`, `README.md` (API table per API-20), `resource-budget.yaml` (overrides) | |

### Dependencies (go.mod)
These are the stack the Conventions already approved. None is new beyond that.
- `github.com/gofiber/fiber/v2` (latest v2.52.x, at least v2.52.9). Fiber's built-in `recover`, `requestid` and `helmet` middleware come from the same module.
- `gorm.io/gorm` (at least v1.31.0)
- `gorm.io/driver/postgres` and `gorm.io/driver/mysql`
- `gorm.io/driver/sqlite`: imported only in `_test.go` files, so the production binary stays CGO-free.
- `github.com/jackc/pgx/v5` and `github.com/go-sql-driver/mysql` become **direct** requires. Justification: they are already transitive dependencies of the GORM drivers, and we need their typed errors (`*pgconn.PgError`, `*mysql.MySQLError`) to detect deadlocks and lock timeouts portably.
- Standard library only for everything else: `time/tzdata` (embedded IANA zones so `tz` works in distroless images), `log/slog`, `math/rand/v2` (retry jitter).

## Architecture
```mermaid
flowchart LR
  subgraph cmd
    MAIN[cmd/api/main.go<br/>run + buildApp]
  end
  subgraph infrastructure
    CFG[config.Load env]
    DBO[database.Open pg/mysql]
    SRV[server.New Fiber + recover, requestid, helmet, BodyLimit 64KB, timeouts, /healthz, /readyz]
  end
  subgraph adapter_http[adapter/http]
    RH[RoomHandler]
    BH[BookingHandler]
    EH[ErrorHandler RFC 9457]
  end
  subgraph usecase
    RS[room.Service]
    BS[booking.Service<br/>now func, defaultLoc]
  end
  subgraph domain
    D[Room, Booking, NewRoom, NewBooking,<br/>DayRange, errors]
  end
  subgraph adapter_repo[adapter/repository/gormrepo]
    RR[RoomRepo]
    BR[BookingRepo<br/>tx: lock room, check, insert]
  end
  PG[(PostgreSQL 17)]
  MY[(MySQL 8.4 / MariaDB 10.6+)]

  MAIN --> CFG & DBO & SRV
  MAIN -. wires .-> RH & BH & RS & BS & RR & BR
  SRV --> RH & BH
  RH --> RS
  BH --> BS
  RH & BH -. errors .-> EH
  RS --> D
  BS --> D
  RS -->|port room.Repository| RR
  BS -->|port booking.Repository| BR
  RR & BR --> DBO
  DBO --> PG
  DBO --> MY
```
Dependency direction: handler -> use case port (declared in `adapter/http`) -> use case -> repository port (declared in `usecase/<feature>/port.go`) <- gormrepo (CA-03, CA-04).

### Key types (sketch, not code)
- `domain.Room{ID int64; Name string; NameKey string; Capacity int; CreatedAt time.Time}`
  - `domain.NewRoom(name string, capacity *int, now time.Time) (Room, error)`: trims, validates, and sets `NameKey = strings.ToLower(trimmed)`.
- `domain.Booking{ID, RoomID int64; BookerName string; Start, End time.Time; Status BookingStatus; CancelledAt *time.Time; CreatedAt time.Time}`
  - `BookingStatus` is `"active"` or `"cancelled"`.
  - Constants `MinBookingDuration = 15*time.Minute` and `MaxBookingDuration = 4*time.Hour`.
  - `domain.NewBooking(roomID int64, bookerName, startRaw, endRaw string, now time.Time) (Booking, error)`: parses RFC 3339 and collects all field errors at once (API-11).
  - `(Booking) Overlaps(start, end time.Time) bool` (half-open). This is the reference semantics that the SQL mirrors; it is unit tested.
  - `(Booking) CanBeCancelledBy(name string, now time.Time) error` returns `ErrBookerMismatch` or `ErrBookingEnded`.
- `domain.DayRange(date string, loc *time.Location) (from, to time.Time, err error)`: computes `[00:00, next 00:00)` in `loc`, converts it to UTC, and uses `AddDate(0,0,1)` so DST is handled correctly.
- `booking.Repository` (port):
  - `Create(ctx, *domain.Booking) error`: atomic, enforces no-overlap. Returns `ErrRoomNotFound`, `ErrBookingOverlap` or `ErrBusy`.
  - `GetByID(ctx, id) (domain.Booking, error)`
  - `ListForRoomInRange(ctx, ListFilter) ([]domain.Booking, error)`: returns `ErrRoomNotFound` when the room does not exist.
  - `MarkCancelled(ctx, id int64, at time.Time) (bool, error)`: the bool is true when a row changed.
- `room.Repository` (port): `Create(ctx, *domain.Room) error`, `GetByID(ctx, id)`, `List(ctx, offset, limit int) ([]domain.Room, int64 /*total*/, error)`.
- The clock is a constructor parameter `now func() time.Time`, as in `booking.NewService(repo, now, defaultLoc)` and `room.NewService(repo, now)`. `main` passes `func() time.Time { return time.Now().UTC() }`. Tests pass a fixed function (UT-11).
- Services truncate `now` to microseconds before using it for `created_at` and `cancelled_at`, so returned values equal stored values on PG and MySQL.

## Sequence

### Create booking (main flow, AC-4.x, AC-5.x)
```mermaid
sequenceDiagram
  autonumber
  participant C as Client
  participant H as BookingHandler
  participant U as booking.Service
  participant D as domain
  participant R as BookingRepo (gormrepo)
  participant DB as PostgreSQL / MySQL
  C->>H: POST /api/v1/rooms/{id}/bookings {booker_name,start_time,end_time}
  H->>H: parseID (400 if not a positive int64); decodeJSON strict (400 malformed/type)
  H->>U: Create(ctx, CreateInput{RoomID, BookerName, StartTime, EndTime})
  U->>D: NewBooking(roomID, name, startRaw, endRaw, now())
  D-->>U: Booking or *ValidationError (422)
  U->>R: Create(ctx, &booking)
  loop attempt 1..3 (retry only on deadlock / serialization failure)
    R->>DB: BEGIN (ISOLATION LEVEL READ COMMITTED)
    R->>DB: SELECT id FROM rooms WHERE id=? FOR UPDATE
    alt no row
      R->>DB: ROLLBACK
      R-->>U: ErrRoomNotFound (404)
    end
    Note over R,DB: concurrent creates/cancel-rebooks for the same room queue here
    R->>DB: SELECT 1 FROM bookings WHERE room_id=? AND status='active'<br/>AND start_at < :end AND start_at >= :start-4h AND end_at > :start LIMIT 1
    alt row found
      R->>DB: ROLLBACK
      R-->>U: ErrBookingOverlap (409)
    end
    R->>DB: INSERT INTO bookings (...) VALUES (...)
    R->>DB: COMMIT (releases room lock)
  end
  R-->>U: booking with ID
  U-->>H: domain.Booking
  H-->>C: 201 + Location /api/v1/bookings/{id} + booking JSON (UTC Z)
  Note over H,C: Any error -> return err -> ErrorHandler -> problem+json
```

### Cancel booking (AC-7.x)
```mermaid
sequenceDiagram
  autonumber
  participant C as Client
  participant H as BookingHandler
  participant U as booking.Service
  participant R as BookingRepo
  participant DB as DB
  C->>H: POST /api/v1/bookings/{id}/cancellation {booker_name}
  H->>H: parseID (400), decodeJSON (400)
  H->>U: Cancel(ctx, id, bookerName)
  U->>U: validate booker_name (422 if empty/blank/>100)
  U->>R: GetByID(id)
  R->>DB: SELECT ... FROM bookings WHERE id=?
  R-->>U: booking or ErrBookingNotFound (404)
  U->>U: name mismatch (EqualFold after trim) -> ErrBookerMismatch (403)
  U->>U: already cancelled -> return as is (200, idempotent)
  U->>U: now >= end -> ErrBookingEnded (409)
  U->>R: MarkCancelled(id, now)
  R->>DB: UPDATE bookings SET status='cancelled', cancelled_at=? WHERE id=? AND status='active'
  alt RowsAffected == 1
    U-->>H: booking{status:cancelled, cancelled_at:now} (built in memory)
  else RowsAffected == 0 (a concurrent cancel won)
    U->>R: GetByID(id) (re-read; return the stored cancelled_at)
  end
  H-->>C: 200 booking JSON
```

### List bookings for a day (AC-6.x)
1. The handler reads `date`, `tz` and `include_cancelled`.
2. The use case resolves the location: `tz` if given, else the default (`DEFAULT_TZ`). It rejects `""` after an explicit `tz=`, rejects `Local`, and rejects unknown names with 422. It then calls `domain.DayRange`.
3. The repository runs one LEFT JOIN query (see the API contract), and returns 404 when no room row is found.

### Create room (AC-1.x)
1. `domain.NewRoom` returns 422 for invalid input.
2. A single `INSERT` runs. If the unique index on `name_key` fires, the repository returns `ErrRoomNameTaken` (409). There is no pre-check: the database constraint decides concurrent duplicates (AC-1.7, DB-08, DB-15).

## Concurrency strategy (no-overlap, AC-5.5 to AC-5.7, AC-7.7)

**Chosen:**
- **Per-room pessimistic lock.** Every booking insert runs in a transaction that first takes `SELECT ... FOR UPDATE` on `rooms.id`, via `tx.Clauses(clause.Locking{Strength: "UPDATE"})` (DB-14, DB-13).
- **Fresh read after the lock.** The overlap check runs as a plain read after the lock is held, and the transaction is opened with `&sql.TxOptions{Isolation: sql.LevelReadCommitted}`.
- **Why READ COMMITTED.** It gives every statement a new snapshot, so the overlap SELECT sees every booking committed by the previous lock holder. This is true on PostgreSQL (its default level) and on InnoDB.
  - On MySQL's default REPEATABLE READ, a plain SELECT can read from an older snapshot. Setting RC explicitly removes that dependency on snapshot timing, which can vary with MariaDB and with `WITH CONSISTENT SNAPSHOT`.
  - RC also avoids InnoDB gap or next-key locks on `bookings`, which are the usual source of deadlocks.
- **Dialect isolation (DB-18).** The isolation setting is in one function, `txOptions(db)` in `tx.go`. It returns RC for `postgres` and `mysql`, and nil for `sqlite` (unit tests).
- **Multiple replicas.** The lock is in the database, so correctness does not depend on in-memory state or the number of replicas (AC-5.7).
- **Lock order.** Every booking-creating transaction locks exactly one room row first and nothing else before it, so creates cannot deadlock each other.
  - The insert's foreign-key check needs a shared or key-share lock on the same `rooms` row. That is compatible with the X lock this transaction already holds.
- **Cancel takes no room lock.** It is one conditional statement: `UPDATE bookings SET status='cancelled', cancelled_at=? WHERE id=? AND status='active'`.
  - Cancel can only *reduce* the number of active bookings, so it can never create an overlap.
  - A concurrent re-book sees one of two states: the booking still active (cancel not yet committed) -> 409, or the booking cancelled (committed) -> 201. Both are allowed by AC-7.7, and two active overlapping bookings are impossible.
  - Two concurrent cancels are resolved by the `status='active'` predicate (one sees RowsAffected=1, the other re-reads; both return 200).
  - Adding a room lock here would cost one statement and extra contention without strengthening the invariant. Needs confirmation (see Decisions D-8).
- **Index-bounded overlap check.** The query adds `start_at >= :start - MaxBookingDuration`, so it reads a narrow range of `idx_bookings_room_status_start` instead of the room's whole history.
  - This is correct only because every stored booking is at most 4 h long. That is guaranteed by domain validation *and* by a CHECK constraint in both migrations.
- **Belt and braces.** `CHECK (end_at > start_at)`, the duration CHECK and the status CHECK exist in both dialects.

**Timeouts, deadlocks and retries (never 5xx for normal contention):**
- Lock wait is bounded per connection through the DSN, with no extra statements:
  - PG: runtime param `lock_timeout=3000`. pgx passes unknown DSN keys as runtime params.
  - MySQL: `innodb_lock_wait_timeout=3`. go-sql-driver sets unknown DSN params as session variables.
  - Documented in the README and the Makefile DSNs.
- `tx.go` classifies errors:
  - Deadlock (PG `40P01`, MySQL `1213`) and serialization failure (`40001`) are retryable. The whole transaction is retried, up to 3 attempts in total, with a context-aware jittered backoff of 5-25 ms x attempt. There is no `time.Sleep` that ignores ctx.
  - Lock timeout (PG `55P03`, MySQL `1205`) is not retried and becomes `domain.ErrBusy`. Exhausting the retries also becomes `ErrBusy`.
  - `ErrBusy` maps to **503** with `Retry-After: 1`, type `/problems/busy`.
- Normal contention, for example 20 to 100 simultaneous requests for one room with transactions of about 1-3 ms each, waits well under 3 s. So these clients get only 201 or 409 (AC-5.5).
- 503 appears only when the database is genuinely stuck. Needs confirmation (D-4).
- Unique violation (`gorm.ErrDuplicatedKey`, via `TranslateError`):
  - `rooms.name_key` -> `ErrRoomNameTaken` (409).
  - Never expected on `bookings`.
  - An FK violation (`gorm.ErrForeignKeyViolated`) cannot happen because the room row is locked and rooms are never deleted. If it does, it maps to `ErrRoomNotFound` (404) defensively.
- Pool interaction: a request waiting for a room lock holds a pool connection. A hot room can therefore take connections that other endpoints need (pool 25, `db_pool_max_open`). `lock_timeout` caps this. The load test should include a hot-room scenario (risk R-2).

**Alternatives compared:**

| Option | PG | MySQL | Verdict |
|---|---|---|---|
| Room row `FOR UPDATE` + check + insert, RC (chosen) | yes | yes | Identical semantics and tests on both. Serializes per room only (fine: bookings per room are low-rate). |
| PG `EXCLUDE USING gist (room_id WITH =, tstzrange(start_at,end_at,'[)') WITH &&) WHERE (status='active')` | yes (needs `btree_gist`) | no equivalent | Rejected as the primary strategy: it would mean two code paths and an untested MySQL path. It could be added later as PG-only defense in depth without changing app code (a 23P01 violation would map to 409). |
| SERIALIZABLE isolation + retry | SSI works | Turns reads into shared next-key locks, so frequent deadlocks under contention | Rejected: different behavior per dialect, and retry storms. |
| Advisory locks (`pg_advisory_xact_lock` / `GET_LOCK`) | yes | session-scoped, not tied to the tx | Rejected: dialect-specific, and the MySQL lock can leak on pooled connections. |
| Slot table with unique (room_id, minute) | yes | yes | Rejected: up to 240 rows per booking, and complex cancel. |
| `UPDATE rooms SET version=version+1` as the lock | yes | yes | Equivalent to FOR UPDATE, but adds write amplification and a schema column. No benefit. |
| In-process mutex | n/a | n/a | Rejected: breaks with multiple replicas (AC-5.7). |

## Time handling
- **Input:** `start_time` and `end_time` are JSON strings parsed with `time.Parse(time.RFC3339, s)`. That layout requires an offset (`Z` or `+hh:mm`), so `2026-12-01T09:00:00` fails with 422 (AC-4.3). A non-string value fails JSON decoding with 400.
- **Precision:** `t.Second() != 0 || t.Nanosecond() != 0` returns 422 "must be minute precision" (AC-4.8). Go's parser accepts fractional seconds, and this check rejects them.
- **Normalization:** `.UTC()` is applied right after parsing (AC-4.10).
- **Rules:**
  - Duration = `end.Sub(start)`, which must be in `[15m, 4h]`, inclusive at both ends (AC-4.5, AC-4.6).
  - `end <= start` returns a 422 on `end_time` (AC-4.4).
  - `start.Before(now)` returns a 422 on `start_time` (AC-4.7). `start == now` is accepted.
- **Output:**
  - `start_time` and `end_time` are formatted as `t.UTC().Format(time.RFC3339)`, for example `"2026-12-01T02:00:00Z"`.
  - `created_at` and `cancelled_at` are formatted as `time.RFC3339Nano` in UTC, with microsecond-truncated values.
  - The DTO maps to strings explicitly, so output never depends on the location the driver returns.
- **Storage:**
  - PostgreSQL: `TIMESTAMPTZ`, DSN `TimeZone=UTC`.
  - MySQL: `DATETIME(6)`, DSN `parseTime=true&loc=UTC&time_zone=%27%2B00%3A00%27`. `time_zone` keeps `CURRENT_TIMESTAMP(6)` defaults in UTC. `TIMESTAMP` is avoided because of the 2038 limit and implicit session conversion.
  - The repository calls `.UTC()` on every time it reads (DB-21).
  - SQLite (tests only) stores text. All values are UTC with zero seconds, so string comparison works for start/end.
- **Day filter:**
  - `date` must match `YYYY-MM-DD` via `time.ParseInLocation("2006-01-02", date, loc)`. `2026-13-01` and `01/12/2026` return 422 (AC-6.6).
  - The range is `[local 00:00, local 00:00 + 1 day)` converted to UTC. For Bangkok, 2026-12-01 becomes `[2026-11-30T17:00Z, 2026-12-01T17:00Z)`, so a booking at 2026-12-01T17:30Z falls on 12-02 (AC-6.7).
  - `tz` is checked with `time.LoadLocation`. Unknown names and `Local` return 422. `DEFAULT_TZ` (default `Asia/Bangkok`) is validated at startup, and a bad value makes startup fail.
  - `time/tzdata` is imported in `cmd/api/main.go` so every IANA zone works in a distroless image.

## API contract
Common rules:
- Base path `/api/v1` (API-02). JSON fields are snake_case (API-04). IDs are JSON numbers (int64).
- Errors are `application/problem+json` (API-07): `{"type","title","status","detail"?,"errors"?:[{"field","message"}]}`.
- Every endpoint can return `500` with `{"type":"about:blank","title":"Internal Server Error","status":500}`, which contains no details (API-08).
- Body limit is 64 KB. A larger body returns `413`. Fiber v2 routes `ErrBodyTooLarge` through the `ErrorHandler`.
- Unknown routes return 404 and wrong methods return 405, both as problem+json.
- **Path ids (AC-2.3, applied to every `{id}`):** an id must match a positive int64 (`strconv.ParseInt` OK and `> 0`). Otherwise the response is 400:
  `{"type":"about:blank","title":"Bad Request","status":400,"detail":"id must be a positive integer","errors":[{"field":"id","message":"must be a positive integer"}]}`.
  A well-formed id that does not exist returns 404.
- **Problem types:**

  | Error | Status | `type` | `title` |
  |---|---|---|---|
  | `*ValidationError` | 422 | `about:blank` | "Validation failed" (+ `errors[]`) |
  | malformed JSON / wrong type / bad path id | 400 | `about:blank` | "Bad Request" |
  | `ErrRoomNotFound` | 404 | `about:blank` | "Not Found" (`detail`: "room not found") |
  | `ErrBookingNotFound` | 404 | `about:blank` | "Not Found" (`detail`: "booking not found") |
  | `ErrRoomNameTaken` | 409 | `/problems/room-name-taken` | "Room name already exists" |
  | `ErrBookingOverlap` | 409 | `/problems/booking-conflict` | "Booking conflict" (`detail`: "the requested time overlaps an existing active booking in this room"; no booker names, no booking ids; AC-5.9) |
  | `ErrBookingEnded` | 409 | `/problems/booking-ended` | "Booking already ended" |
  | `ErrBookerMismatch` | 403 | `/problems/booker-mismatch` | "Booker name does not match" |
  | `ErrBusy` | 503 | `/problems/busy` | "Service busy, retry" (+ `Retry-After: 1`) |

- **Validation precedence:** 400 (path/JSON) -> 422 (field validation, no DB access) -> 404 (resource) -> 403 -> 409. This lets validation reject bad input before any DB round trip.

### Room JSON
`{"id":1,"name":"Alpha","capacity":10,"created_at":"2026-11-21T03:04:05.123456Z"}`

### Booking JSON
`{"id":7,"room_id":1,"booker_name":"Somchai","start_time":"2026-12-01T02:00:00Z","end_time":"2026-12-01T03:00:00Z","status":"active","cancelled_at":null,"created_at":"2026-11-21T03:04:05.123456Z"}`

### Endpoint checklists

```
POST /api/v1/rooms
Auth: public (no auth in scope)          Idempotent: no
Request: body {"name": string (required, trimmed, 1-100 runes), "capacity": integer (required, 1-1000)}
  DTO: Name string, Capacity *int (nil -> 422 "is required"); unknown fields -> 400
201: Room JSON + Location: /api/v1/rooms/{id}            (AC-1.1, AC-1.2)
4xx: 400 malformed JSON / capacity "ten" or 10.5 / unknown field (AC-1.5, AC-1.8)
     409 room-name-taken (case-insensitive after trim, DB unique on name_key) (AC-1.6, AC-1.7)
     413 body > 64 KB
     422 name empty/blank/>100 runes; capacity missing/<1/>1000 (all field errors at once) (AC-1.3-1.5)
Side effects: INSERT rooms
SQL budget: 1 (INSERT)   [create budget 2 - OK]
```

```
GET /api/v1/rooms?page=1&page_size=20
Auth: public                              Idempotent: yes (safe)
Request: query page int >=1 <=10000 (default 1), page_size int 1..100 (default 20); unknown params ignored
200: {"data":[Room...], "page":{"page":1,"page_size":20,"total":25}}   data is [] never null
     Ordered by name_key ASC, id ASC (case-insensitive name order, identical on PG/MySQL; see Data model)
     Page beyond end -> 200 with data [] and the real total (AC-3.2, AC-3.4)
4xx: 422 page/page_size out of range or non-numeric (field errors on "page"/"page_size") (AC-3.3)
Side effects: none
SQL budget: 2 (SELECT COUNT(*) FROM rooms; SELECT id,name,capacity,created_at ... ORDER BY name_key,id LIMIT ? OFFSET ?)
            -> override needed (list budget 1); OFFSET allowed: rooms is a small bounded table (DB-03)
```

```
GET /api/v1/rooms/{id}
Auth: public                              Idempotent: yes
Request: path id positive int64
200: Room JSON (AC-2.1)
4xx: 400 invalid id format (AC-2.3); 404 room not found (AC-2.2)
SQL budget: 1 (SELECT id,name,capacity,created_at FROM rooms WHERE id=? -- Take, DB-06)
```

```
POST /api/v1/rooms/{id}/bookings
Auth: public                              Idempotent: no (Idempotency-Key not in scope; duplicates are refused by 409 overlap anyway - API-17 note)
Request: path id; body {"booker_name": string (required, trimmed, 1-100 runes),
                        "start_time": string RFC 3339 with offset, minute precision,
                        "end_time": string RFC 3339 with offset, minute precision}
         rules: end > start; 15m <= end-start <= 4h; start >= now (instant)
201: Booking JSON (UTC Z) + Location: /api/v1/bookings/{id}   (AC-4.1, AC-4.10, AC-5.3, AC-5.4, AC-5.8)
4xx: 400 invalid id / malformed JSON / non-string times / unknown field
     404 room not found (AC-4.2)
     409 booking-conflict (AC-5.1, AC-5.2, AC-5.5, AC-5.9)
     413 body too large
     422 field errors: booker_name, start_time, end_time (AC-4.3-4.9)
5xx: 503 busy (lock timeout / retries exhausted; abnormal only) + Retry-After: 1
Side effects: INSERT bookings (status active); room row locked for the tx duration
SQL budget: per dialect (user-approved 2026-11-21, F-1): PostgreSQL 4, MySQL 5, SQLite 3 counted statements per attempt
            (SELECT rooms FOR UPDATE; SELECT 1 overlap; INSERT; + SET LOCAL lock_timeout on PG, + SET SESSION set/reset on MySQL)
            + BEGIN/COMMIT (not counted by testutil callbacks; MySQL driver also sends SET TRANSACTION ISOLATION)
            -> override needed (create budget 2). Retries (deadlock only, not expected) at most 3 attempts.
```

```
GET /api/v1/rooms/{id}/bookings?date=YYYY-MM-DD[&tz=IANA][&include_cancelled=true|false]
Auth: public                              Idempotent: yes
Request: date required (YYYY-MM-DD); tz optional IANA (default DEFAULT_TZ=Asia/Bangkok);
         include_cancelled optional "true"/"false" (default false; anything else -> 422)
200: {"data":[Booking...], "date":"2026-12-01", "tz":"Asia/Bangkok", "truncated":false}
     bookings overlapping [day start, next day start) in tz, ordered start_time ASC, id ASC
     data [] when none (AC-6.8); past dates allowed (AC-6.9); booker_name included (see D-6)
     Not page-paginated: naturally bounded by the day (<= 96 active + 2 spanning); hard cap 1000 rows,
     "truncated": true if more (only reachable with many cancelled rows + include_cancelled). (API-14 exception, DB-05 bound)
4xx: 400 invalid id; 404 room not found (AC-6.8); 422 date missing/invalid, tz invalid, include_cancelled invalid (AC-6.6, AC-6.7)
SQL budget: 1 (rooms LEFT JOIN bookings, see Data model)   [list budget 1 - OK]
```

```
GET /api/v1/bookings/{id}            (NEW - proposed so the Location header of POST bookings resolves; see D-2)
Auth: public                              Idempotent: yes
200: Booking JSON;  4xx: 400 invalid id, 404 not found
SQL budget: 1
```

```
POST /api/v1/bookings/{id}/cancellation      (API-01 sub-resource for a non-CRUD action; requirements' indicative /cancel - see D-1)
Auth: public (booker_name check is a convenience guard, not security)     Idempotent: yes (repeat -> 200 unchanged)
Request: path id; body {"booker_name": string required, trimmed, 1-100}
200: Booking JSON with status "cancelled", cancelled_at set (AC-7.1); already cancelled -> 200, original cancelled_at (AC-7.5)
4xx: 400 invalid id / malformed JSON
     403 booker-mismatch, booking unchanged (AC-7.4)
     404 booking not found (AC-7.3)
     409 booking-ended (now >= end_time) (AC-7.6); in progress (start <= now < end) is cancellable
     413 body too large
     422 booker_name missing/blank/>100 (AC-7.4)
Precedence: 422 -> 404 -> 403 -> (cancelled? 200) -> 409 ended -> update
Side effects: UPDATE bookings status/cancelled_at (row kept - soft cancel)
SQL budget: 2 typical (SELECT booking; conditional UPDATE), 3 max (re-read when a concurrent cancel won)  [update budget 3 - OK]
```

```
GET /healthz  -> 204 (liveness, no DB)
GET /readyz   -> 204 when sqlDB.PingContext(1s) succeeds, else 503 problem (readiness)   SQL budget: 0 statements (ping)
```

## Data model
```mermaid
erDiagram
  ROOMS ||--o{ BOOKINGS : has
  ROOMS {
    bigint id PK
    varchar_100 name "trimmed display name"
    varchar_255 name_key UK "lower(trim(name)), binary collation"
    int capacity "CHECK 1..1000"
    timestamp created_at "UTC"
  }
  BOOKINGS {
    bigint id PK
    bigint room_id FK
    varchar_100 booker_name
    timestamp start_at "UTC, minute precision"
    timestamp end_at "UTC, CHECK end>start, 15m..4h"
    varchar_16 status "active|cancelled"
    timestamp cancelled_at "NULL unless cancelled"
    timestamp created_at "UTC"
  }
```

### Case-insensitive unique room name (portable, DB-08/DB-09)
- The domain computes `name_key = strings.ToLower(strings.TrimSpace(name))`, and the repository writes it on INSERT. A unique constraint `uq_rooms_name_key` on that column decides duplicates. No functional index, no `citext`, no collation-dependent equality.
- The column uses a **binary collation**: PG `COLLATE "C"`, MySQL/MariaDB `utf8mb4_bin`. The two databases therefore agree byte for byte. With MySQL's default `utf8mb4_0900_ai_ci`, "é" and "e" would collide on MySQL but not on PG.
- The list sorts by `name_key, id`. That order is identical on both databases (code-point order of the lowercased name) and is backed by the unique index.
- `name_key` is `VARCHAR(255)` because `ToLower` can expand a few runes, such as `İ`. That is 1020 bytes in utf8mb4, under the InnoDB 3072-byte index limit.
- Unicode NFC normalization is out of scope; see Trade-offs.

### Indexes (DB-07, DB-08)
- `rooms`: PK `id`; `uq_rooms_name_key (name_key)`. The unique index serves both uniqueness and `ORDER BY name_key, id`. InnoDB secondary indexes carry the PK, and PG has no ties because the key is unique.
- `bookings`: PK `id`; `idx_bookings_room_status_start (room_id, status, start_at, end_at)`:
  - equality columns first (`room_id`, `status`), then the range (`start_at`); `end_at` is included so the overlap filter is evaluated from the index (covering for the `SELECT 1`).
  - It also serves the FK on `room_id`, because it is the leftmost column (DB-08; MySQL requires an index whose first column is the FK column).
  - It serves the day list (`status IN (...)` gives one or two index ranges).
  - This meets the NFR "index on room_id, start_time, end_time".

### GORM models (`gormrepo/models.go`, CA-09; tags used for SQLite AutoMigrate only, DB-19)
```go
type roomModel struct {
    ID        int64     `gorm:"primaryKey"`
    Name      string    `gorm:"size:100;not null"`
    NameKey   string    `gorm:"size:255;not null;uniqueIndex:uq_rooms_name_key"`
    Capacity  int       `gorm:"not null"`
    CreatedAt time.Time `gorm:"not null"`
}
func (roomModel) TableName() string { return "rooms" }

type bookingModel struct {
    ID          int64      `gorm:"primaryKey"`
    RoomID      int64      `gorm:"not null;index:idx_bookings_room_status_start,priority:1"`
    BookerName  string     `gorm:"size:100;not null"`
    Status      string     `gorm:"size:16;not null;default:active;index:idx_bookings_room_status_start,priority:2"`
    StartAt     time.Time  `gorm:"not null;index:idx_bookings_room_status_start,priority:3"`
    EndAt       time.Time  `gorm:"not null;index:idx_bookings_room_status_start,priority:4"`
    CancelledAt *time.Time
    CreatedAt   time.Time  `gorm:"not null"`
}
func (bookingModel) TableName() string { return "bookings" }

// projection for the day list (LEFT JOIN -> nullable booking columns)
type roomBookingRow struct {
    RoomID      int64
    ID          *int64
    BookerName  *string
    StartAt     *time.Time
    EndAt       *time.Time
    Status      *string
    CancelledAt *time.Time
    CreatedAt   *time.Time
}
```
Compile-time assertions: `var _ room.Repository = (*RoomRepo)(nil)` and `var _ booking.Repository = (*BookingRepo)(nil)` (CA-18).

### Queries (all `WithContext(ctx)` (DB-16), placeholders only (DB-17), explicit columns (DB-01))
- **Lock room:** `tx.Model(&roomModel{}).Select("id").Where("id = ?", id).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&lockedRow)`. `ErrRecordNotFound` maps to `ErrRoomNotFound`.
- **Overlap:** `Model(&bookingModel{}).Select("1").Where("room_id = ? AND status = ? AND start_at < ? AND start_at >= ? AND end_at > ?", roomID, "active", end, start.Add(-domain.MaxBookingDuration), start).Limit(1).Scan(&one)` (DB-04).
- **Day list (one query):**
  ```sql
  SELECT r.id AS room_id, b.id, b.booker_name, b.start_at, b.end_at, b.status, b.cancelled_at, b.created_at
  FROM rooms AS r
  LEFT JOIN bookings AS b
    ON b.room_id = r.id AND b.status IN (?) AND b.start_at < ? AND b.start_at >= ? AND b.end_at > ?
  WHERE r.id = ?
  ORDER BY b.start_at ASC, b.id ASC
  LIMIT 1001
  ```
  Bind values in order: statuses, `dayEnd`, `dayStart - 4h`, `dayStart`, room id.
  - Zero rows mean the room was not found (404).
  - One row with `b.id IS NULL` means the room exists with no bookings (`[]`).
  - Mapped with `.Table("rooms AS r").Select(...).Joins(...).Scan(&rows)`.
- **Rooms list:** `Model(&roomModel{}).Count(&total)`, then `Select("id, name, capacity, created_at").Order("name_key ASC, id ASC").Limit(n).Offset(off).Find(&rows)`.
- **Cancel:** `Model(&bookingModel{}).Where("id = ? AND status = ?", id, "active").Updates(map[string]any{"status": "cancelled", "cancelled_at": at})` (DB-10). Check `RowsAffected` (DB-11). Status always changes, so the MySQL "0 rows when values are unchanged" case does not apply.

## Migration plan
- Version `0001_init` exists in both `migrations/postgres` and `migrations/mysql`, applied with golang-migrate run through Docker (as in the example Makefile; not a Go dependency).
- **Nothing destructive in up.** The only destructive file is `0001_init.down.sql` (`DROP TABLE IF EXISTS bookings; DROP TABLE IF EXISTS rooms;`). It is the rollback of the initial schema, deletes all data, and must not be run after go-live (flagged).
- Tables are created empty, so no online-index concerns.

### migrations/postgres/0001_init.up.sql (sketch)
```sql
CREATE TABLE rooms (
    id         BIGSERIAL    PRIMARY KEY,
    name       VARCHAR(100) NOT NULL,
    name_key   VARCHAR(255) COLLATE "C" NOT NULL,
    capacity   INTEGER      NOT NULL,
    created_at TIMESTAMPTZ  NOT NULL DEFAULT now(),
    CONSTRAINT uq_rooms_name_key UNIQUE (name_key),
    CONSTRAINT ck_rooms_capacity CHECK (capacity BETWEEN 1 AND 1000),
    CONSTRAINT ck_rooms_name     CHECK (length(name) > 0)
);
CREATE TABLE bookings (
    id           BIGSERIAL    PRIMARY KEY,
    room_id      BIGINT       NOT NULL,
    booker_name  VARCHAR(100) NOT NULL,
    start_at     TIMESTAMPTZ  NOT NULL,
    end_at       TIMESTAMPTZ  NOT NULL,
    status       VARCHAR(16)  NOT NULL DEFAULT 'active',
    cancelled_at TIMESTAMPTZ  NULL,
    created_at   TIMESTAMPTZ  NOT NULL DEFAULT now(),
    CONSTRAINT fk_bookings_room     FOREIGN KEY (room_id) REFERENCES rooms (id),
    CONSTRAINT ck_bookings_range    CHECK (end_at > start_at),
    CONSTRAINT ck_bookings_duration CHECK (end_at - start_at BETWEEN INTERVAL '15 minutes' AND INTERVAL '4 hours'),
    CONSTRAINT ck_bookings_status   CHECK (status IN ('active', 'cancelled')),
    CONSTRAINT ck_bookings_cancel   CHECK ((status = 'cancelled') = (cancelled_at IS NOT NULL))
);
-- Supports: overlap check (room_id = ? AND status = 'active' AND start_at range AND end_at > ?) and day list; also FK index.
CREATE INDEX idx_bookings_room_status_start ON bookings (room_id, status, start_at, end_at);
```

### migrations/mysql/0001_init.up.sql (sketch; MySQL 8.0.16+ enforces CHECK; MariaDB 10.6+)
```sql
CREATE TABLE rooms (
    id         BIGINT       NOT NULL AUTO_INCREMENT PRIMARY KEY,
    name       VARCHAR(100) NOT NULL,
    name_key   VARCHAR(255) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
    capacity   INT          NOT NULL,
    created_at DATETIME(6)  NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    CONSTRAINT uq_rooms_name_key UNIQUE (name_key),
    CONSTRAINT ck_rooms_capacity CHECK (capacity BETWEEN 1 AND 1000),
    CONSTRAINT ck_rooms_name     CHECK (CHAR_LENGTH(name) > 0)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;

CREATE TABLE bookings (
    id           BIGINT       NOT NULL AUTO_INCREMENT PRIMARY KEY,
    room_id      BIGINT       NOT NULL,
    booker_name  VARCHAR(100) NOT NULL,
    start_at     DATETIME(6)  NOT NULL,
    end_at       DATETIME(6)  NOT NULL,
    status       VARCHAR(16)  CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT 'active',
    cancelled_at DATETIME(6)  NULL,
    created_at   DATETIME(6)  NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    CONSTRAINT fk_bookings_room     FOREIGN KEY (room_id) REFERENCES rooms (id),
    CONSTRAINT ck_bookings_range    CHECK (end_at > start_at),
    CONSTRAINT ck_bookings_duration CHECK (TIMESTAMPDIFF(SECOND, start_at, end_at) BETWEEN 900 AND 14400),
    CONSTRAINT ck_bookings_status   CHECK (status IN ('active', 'cancelled')),
    CONSTRAINT ck_bookings_cancel   CHECK ((status = 'cancelled') = (cancelled_at IS NOT NULL)),
    INDEX idx_bookings_room_status_start (room_id, status, start_at, end_at)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
-- MariaDB: table COLLATE utf8mb4_unicode_ci (0900_ai_ci does not exist); name_key utf8mb4_bin is the same.
-- MariaDB with READ COMMITTED requires binlog_format ROW or MIXED (default MIXED is fine).
```
Down migrations (both dialects): `DROP TABLE IF EXISTS bookings; DROP TABLE IF EXISTS rooms;`

### Dialect notes
- These features are dialect-specific and are confined to the migration files: `BIGSERIAL` vs `AUTO_INCREMENT`, `TIMESTAMPTZ` vs `DATETIME(6)`, `COLLATE "C"` vs `utf8mb4_bin`, `INTERVAL` vs `TIMESTAMPDIFF`.
- Repository SQL is portable. The only dialect switch is `txOptions` (DB-18).
- T4 must verify that MySQL 8.4 accepts `TIMESTAMPDIFF` in a CHECK (it is deterministic, so it should). If MySQL rejects it, drop that one constraint on MySQL and record it. The domain still enforces the duration.

## Security
- **No authn/authz in scope** (requirements).
  - `booker_name` matching on cancel is a convenience control, not security. Anyone who knows an id and a name can cancel. This is documented in the README.
  - Booking ids are sequential, and booker names are visible through the day list and `GET /bookings/{id}`. This is an accepted risk until auth exists (D-6).
- **Input:**
  - Strict JSON (unknown fields and trailing data rejected) and a 64 KB `BodyLimit` (API-10).
  - All limits are validated: names up to 100 runes, capacity, page bounds (page_size up to 100, page up to 10000 to bound OFFSET), date/tz format, and the include_cancelled enum (API-11).
  - Query and path values are converted immediately and not retained (API-13).
- **SQL:** GORM placeholders only. No dynamic ORDER BY: the order is fixed (DB-17).
- **Errors:** no SQL text, driver messages or stack traces in responses. 5xx are logged server-side with the request id (API-08).
- **Server (API-19):**
  - `ReadTimeout` 5s, `WriteTimeout` 10s, `IdleTimeout` 60s.
  - Fiber `recover`, `requestid` and `helmet` (`X-Content-Type-Options: nosniff` and related headers).
  - No CORS middleware (no browser client in scope, so no `*`).
- **Rate limiting:** not in app scope. Recommend ingress-level limits in K8s (delivery phase). A Fiber in-memory limiter would be per replica and is not added.
- **Secrets:** `DB_DSN` comes only from env / K8s Secret, never committed. The docker-compose credentials are local-only (CA-14).
- **Logging:** slog JSON with `request_id`. Booking conflicts (409 booking-conflict) are logged at **info** in the `ErrorHandler` with `room_id`, without booker names (NFR observability).

## Error handling
Domain errors in `internal/domain/errors.go` (CA-12), all written in T2:
```
ErrNotFound, ErrConflict, ErrInvalidInput (as example)
ErrRoomNotFound    = fmt.Errorf("room %w", ErrNotFound)
ErrBookingNotFound = fmt.Errorf("booking %w", ErrNotFound)
ErrRoomNameTaken   = fmt.Errorf("room name taken: %w", ErrConflict)
ErrBookingOverlap  = fmt.Errorf("booking overlap: %w", ErrConflict)
ErrBookingEnded    = fmt.Errorf("booking ended: %w", ErrConflict)
ErrBookerMismatch  = errors.New("booker mismatch")      // -> 403
ErrBusy            = errors.New("storage busy")         // -> 503
*ValidationError (Fields []FieldError; Is(ErrInvalidInput))
```
- Mapping happens in exactly one place, `adapter/http/errors.go` `ErrorHandler` (CA-11, API-09). It checks specific errors before generic ones, matching the Problem types table above.
- `*fiber.Error` keeps its code: 400, 404 route, 405, 413.
- Anything else returns 500 without details and is logged at error level.
- Repositories translate:
  - `gorm.ErrRecordNotFound` -> the specific NotFound error
  - `gorm.ErrDuplicatedKey` -> `ErrRoomNameTaken`
  - deadlock/serialization -> retry, then `ErrBusy`
  - lock timeout -> `ErrBusy`
  - everything else is wrapped with `%w` and becomes a 500.
- Handlers only `return err` (CA-07).

## Config and deployment
Env vars (`internal/infrastructure/config`, CA-14):

| Var | Default | Notes |
|---|---|---|
| `HTTP_ADDR` | `:8080` | |
| `DB_DRIVER` | `postgres` | `postgres` or `mysql` |
| `DB_DSN` | required | Secret. PG example: `host=... user=... password=... dbname=roombooking port=5432 sslmode=disable TimeZone=UTC lock_timeout=3000`. MySQL example: `user:pass@tcp(host:3306)/roombooking?parseTime=true&loc=UTC&charset=utf8mb4&time_zone=%27%2B00%3A00%27&innodb_lock_wait_timeout=3` |
| `DB_MAX_OPEN_CONNS` / `DB_MAX_IDLE_CONNS` | `25` / `25` | DB-20 |
| `DB_CONN_MAX_LIFETIME` | `30m` | |
| `DEFAULT_TZ` | `Asia/Bangkok` | Validated with `time.LoadLocation` at startup (OQ-1) |
| `SHUTDOWN_TIMEOUT` | `10s` | CA-15 |
| `LOG_LEVEL` | `info` | |

### docker-compose.yml
- `postgres:17` and `mysql:8.4`, mirroring the example, with user/password/db `roombooking`, healthchecks, and ports 5432/3306.
- An optional `mariadb:11` service on port 3307, behind a `mariadb` profile, for an extra compatibility run.
- An optional `api` service (profile `app`) built from the Dockerfile.

### Makefile
- Targets: `fmt`, `vet` (including `-tags=integration`), `test`, `test-integration`, `bench`, `run-pg`, `run-mysql`, `migrate-pg`, `migrate-mysql` (golang-migrate image), `migrate-down-*` (marked destructive).
- DSNs include the timezone and lock-timeout params above.

### Dockerfile
- Multi-stage: `golang:1.26` build with `CGO_ENABLED=0`, then `gcr.io/distroless/static:nonroot`.
- Binary only. Zones are embedded through `time/tzdata`.

### Kubernetes (delivery phase, design impact only)
- Deployment with at least 2 replicas. That is safe because locking is in the database.
- ConfigMap: `DB_DRIVER`, `DEFAULT_TZ`, `HTTP_ADDR`, `LOG_LEVEL`. Secret: `DB_DSN`.
- Probes: liveness `/healthz`, readiness `/readyz`.
- `terminationGracePeriodSeconds: 30`, which is greater than `SHUTDOWN_TIMEOUT`.
- Migrations run as a pre-deploy Job (`migrate/migrate` with `-path /migrations/<driver>`; the migrations are mounted from a ConfigMap or baked into a small image) before rollout. The app never auto-migrates (DB-19).
- Resources: requests `100m` / `64Mi`, limits `500m` / `150Mi` (`max_rss_mb: 150`).
- DB pool total = replicas x 25. This must stay below the DB `max_connections`.

## How tests run
- **Unit (`go test ./... -race -count=1`, no network, UT-06):**
  - domain: table tests for every boundary (UT-01, UT-03):
    - lengths 100/101
    - capacity 0/1/1000/1001
    - durations 14m59s/15m/4h/4h0m1s
    - start == now and start == now - 1ns
    - non-zero seconds, missing offset
    - day boundaries, Bangkok vs UTC
    - `Overlaps` half-open cases
  - usecase: hand-written fake repositories plus a fixed `now` (UT-07, UT-11). Asserts errors with `errors.Is/As` (UT-05) and the cancel precedence.
  - handler: `fiber.New` with the real `ErrorHandler` and a fake use case via `app.Test`, covering every status per endpoint (UT-04): Content-Type, Location, problem shape, no leaks. Includes `testutil.CheckGoroutineLeak` (UT-10).
  - repository on **SQLite in-memory** (`AutoMigrateForTests`):
    - CRUD, mapping, NotFound, duplicate name_key, overlap logic (sequential), day-list LEFT JOIN, include_cancelled, cancel conditional update
    - query budgets via `testutil.AssertMaxQueries` (UT-09)
    - The GORM sqlite dialector drops `clause.Locking` (verified in `gorm.io/driver/sqlite@v1.6.0/sqlite.go`), and `txOptions` returns nil there. So SQLite **cannot** validate `FOR UPDATE` or isolation, and concurrency is integration-only.
  - `tx_test.go` tests the retry loop and error classification with synthetic `*pgconn.PgError` / `*mysql.MySQLError` values, no DB needed.
- **Integration (`//go:build integration`, `make test-integration`, local docker compose DBs only):**
  - `gormrepo/integration_test.go`:
    - runs the same repo suite on PostgreSQL and MySQL (and MariaDB when `TEST_MARIADB_DSN` is set)
    - the schema comes from the **real SQL migrations** via `testutil.ApplyMigrations`, including down then up, so CHECKs, collations and indexes are exercised
    - `EXPLAIN` sanity checks are optional
  - `gormrepo/concurrency_integration_test.go`, per dialect:
    - (a) 30 goroutines, identical and overlapping ranges, same room: exactly 1 success, 29 `ErrBookingOverlap`, 0 other errors, exactly 1 active row in the DB (AC-5.5)
    - (b) 20 back-to-back slots concurrently: all succeed (AC-5.6)
    - (c) same-name room creates: 1 success, the rest `ErrRoomNameTaken` (AC-1.7)
    - (d) cancel racing a re-book, repeated 50 times: never two active overlapping rows, and the re-book is either success or overlap (AC-7.7)
    - Goroutines start together using a `sync.WaitGroup` and a closed channel as a start gate, with no sleeps. `MaxOpenConns` is at least N, so each goroutine gets its own connection.
  - `cmd/api/api_integration_test.go`:
    - builds the real app with `buildApp` against PG and MySQL
    - fires 20 concurrent `POST /api/v1/rooms/{id}/bookings` through `app.Test`
    - asserts the status multiset is {201: 1, 409: 19}, that no 5xx occurred, and that the 409 body type is `/problems/booking-conflict` with no booker names (AC-5.5, AC-5.7, AC-5.9)
- **Resource tests** (`resource-test` skill, later phase): query budgets above, benchmarks on create and list, and load against compose DBs.

## SQL budget summary and resource-budget.yaml overrides

| Endpoint | Counted statements | Default budget | Override |
|---|---|---|---|
| POST /rooms | 1 | create 2 | - |
| GET /rooms | 2 | list 1 | **2** (COUNT required by AC-3.1; bounded small table) |
| GET /rooms/{id} | 1 | get 1 | - |
| POST /rooms/{id}/bookings | PG 4 / MySQL 5 / SQLite 3 (+BEGIN/COMMIT) | create 2 | **per dialect** (lock + check + insert + in-code lock timeout; approved 2026-11-21 F-1) |
| GET /rooms/{id}/bookings | 1 | list 1 | - |
| GET /bookings/{id} | 1 | get 1 | - |
| POST /bookings/{id}/cancellation | 2 (3 max) | update 3 | - |

Proposed addition to `resource-budget.yaml` (task T15):
```yaml
sql:
  max_queries_per_request:
    overrides:
      "GET /api/v1/rooms": 2                 # COUNT(*) + page; rooms table is small/bounded (OFFSET ok)
      "POST /api/v1/rooms/{id}/bookings": {postgres: 4, mysql: 5, sqlite: 3}  # lock + overlap + INSERT + lock timeout, one tx
```

## Trade-offs / alternatives
- **Overlap enforcement in the repository rather than the use case.** The no-overlap invariant is enforced atomically by `BookingRepo.Create`: lock, check and insert in one transaction.
  - Considered: a use-case-level `TxManager` port with `LockRoom`, `HasOverlap` and `Insert`. Rejected: it leaks transaction handles through ports, adds 2 interfaces nothing else uses (CA-19), and makes the use case depend on locking semantics.
  - The rule is still defined in the domain (`Overlaps`, `MaxBookingDuration`) and tested there. The repository enforces it the way a unique constraint is enforced (CA-08 spirit: storage enforces integrity and returns a domain error).
  - Risk: the SQL and `Overlaps` could drift. This is mitigated by running the shared repo suite on all three engines with the same boundary table as the domain tests.
- **Rejected concurrency alternatives:** see the table in Concurrency strategy. The PG EXCLUDE constraint is kept as an optional future PG-only hardening.
- **Page/offset pagination for rooms** instead of a keyset cursor (API-14/15 prefer a cursor and no total): AC-3.1 requires `page`/`total`, and the table is small.
- **Day list is not paginated** but has a hard cap with `truncated` (API-14 exception), because it is naturally bounded.
- **`name_key` column instead of `citext` or a `lower()` functional index:** portable, the same uniqueness on both databases, and an indexable sort.
  - Cost: one redundant column.
  - Unicode NFC normalization ("é" composed vs decomposed) is not done, because it would need `golang.org/x/text`. Recorded as a known limitation.
- **Raw RFC 3339 strings go to the domain** (`NewBooking` parses them) instead of being parsed in the handler. That way all field errors (format plus rules) come back in one 422 (API-11). Parsing uses only stdlib `time` (CA-01 OK).
- **Validation before the existence check:** a request that is invalid *and* targets a missing room gets 422, not 404. This saves a DB round trip, and the order is documented.
- **No Idempotency-Key** (API-17): retries are safe because a repeated create gets 409 overlap rather than a duplicate. Clients should treat 409 after a timeout as "check the day list".
- **Cancel without a room lock:** see Concurrency strategy (D-8).

## Task breakdown
The test-first rule (UT, `go-unit-test`) applies to every task. Done-when for every task: `go build ./... && go vet ./... && go test ./... -race -count=1` is green.

| Task | Goal | Files | Depends on | Done when (AC) |
|---|---|---|---|---|
| T1 | Module deps + local infra | `go.mod`, `go.sum`, `docker-compose.yml`, `Makefile`, `.dockerignore` | - | deps resolve; `docker compose up -d --wait postgres mysql` healthy (infra for AC-5.7) |
| T2 | Domain errors + Room | `internal/domain/errors.go` (all errors listed above), `room.go`, `room_test.go` | T1 | AC-1.2, 1.3, 1.4, 1.5 (missing->422 at domain), name_key for 1.6 |
| T3 | Domain Booking + day range | `internal/domain/booking.go`, `day.go`, `booking_test.go`, `day_test.go` | T2 | AC-4.3-4.10, 5.1-5.3 (Overlaps), 6.2, 6.3, 6.6, 6.7 (DayRange), 7.4 (name), 7.6 (ended) |
| T4 | SQL migrations, both dialects + migration helper | `migrations/postgres/0001_init.{up,down}.sql`, `migrations/mysql/0001_init.{up,down}.sql`, `internal/testutil/migrate.go` | T1 | `make migrate-pg` / `migrate-mysql` up/down/up clean; CHECK, collation and index as designed (AC-1.6, 1.7, 5.7 infra) |
| T5 | Room use case | `internal/usecase/room/{port.go,service.go,service_test.go}` | T2 | AC-1.1, 1.6 (error propagation), 2.1, 2.2, 3.1-3.4 (page math/defaults/limits) |
| T6 | Booking use case | `internal/usecase/booking/{port.go,service.go,service_test.go}` | T3 | AC-4.1, 4.2, 4.7 (clock), 5.8, 6.1, 6.4, 6.7 (tz/default), 6.8, 6.9, 7.1, 7.3-7.6 (precedence, idempotent) |
| T7 | GORM models + RoomRepo (SQLite tests) | `internal/adapter/repository/gormrepo/{models.go,room_repo.go,room_repo_test.go}` | T3, T5 | AC-1.1, 1.6, 2.1, 2.2, 3.1-3.4; budgets 1/1/2 |
| T8 | BookingRepo + tx/retry/classifier (SQLite + synthetic errors) | `gormrepo/{booking_repo.go,tx.go,booking_repo_test.go,tx_test.go}` | T6, T7 | AC-4.2, 5.1-5.4, 5.8, 6.1-6.5, 6.8, 7.1, 7.5; budgets 3/1/1/2-3; retry/ErrBusy mapping |
| T9 | Integration suites PG + MySQL (+MariaDB optional) | `gormrepo/{integration_test.go,concurrency_integration_test.go}` | T4, T8 | AC-1.7, 5.5, 5.6, 5.7, 7.7; full repo suite on real migrations |
| T10 | HTTP common: Problem/ErrorHandler, strict decode, parseID, query helpers | `internal/adapter/http/{errors.go,request.go,errors_test.go}` | T2 | AC-1.8, 2.3 (400), 5.9 (problem type), 413 shape, 5xx no leak |
| T11 | Room handler + DTOs | `internal/adapter/http/{room_dto.go,room_handler.go,room_handler_test.go}` | T5, T10 | AC-1.1-1.8, 2.1-2.3, 3.1-3.4 at HTTP level (all statuses) |
| T12 | Booking handler + DTOs | `internal/adapter/http/{booking_dto.go,booking_handler.go,booking_handler_test.go}` | T6, T10 | AC-4.1-4.10, 5.1, 5.9, 6.1-6.9, 7.1-7.6 at HTTP level (all statuses) |
| T13 | Config + database open | `internal/infrastructure/config/{config.go,config_test.go}`, `internal/infrastructure/database/database.go` | T1 | env parsing, DEFAULT_TZ validation (OQ-1), pool settings, TranslateError |
| T14 | Server + composition root + HTTP e2e concurrency | `internal/infrastructure/server/server.go`, `cmd/api/main.go`, `cmd/api/api_integration_test.go` | T8, T11, T12, T13 | app boots on PG and MySQL; /healthz, /readyz; AC-5.5, 5.7, 5.9 end to end |
| T15 | Delivery docs/artifacts | `Dockerfile`, `README.md` (API table, DSNs, limitations), `resource-budget.yaml` (overrides) | T14 | image builds CGO-free; API-20 documentation; budget overrides recorded |

### Parallel groups (no shared files within a group)
- **G1:** T1
- **G2:** T2, T4, T13. Depend only on T1.
- **G3:** T3 (needs T2), T5 (needs T2), T10 (needs T2)
- **G4:** T6 (needs T3), T7 (needs T3, T5), T11 (needs T5, T10)
- **G5:** T8 (needs T6, T7), T12 (needs T6, T10)
- **G6:** T9 (needs T4, T8), T14 (needs T8, T11, T12, T13)
- **G7:** T15

Critical path: T1 -> T2 -> T3 -> T6 -> T8 -> T9/T14 -> T15.

## AC -> task traceability

| AC | Tasks | Test level |
|---|---|---|
| AC-1.1 | T2, T5, T7, T11 | usecase, repo, handler (201 + Location) |
| AC-1.2 | T2, T11 | domain, handler |
| AC-1.3 | T2, T11 | domain (0/100/101 runes), handler 422 |
| AC-1.4 | T2, T11 | domain (0, -5, 1, 1000, 1001), handler 422 |
| AC-1.5 | T2, T10, T11 | handler 400 ("ten", 10.5), 422 (missing) |
| AC-1.6 | T2, T4, T7, T11 | repo SQLite + integration, handler 409 |
| AC-1.7 | T4, T9 | integration concurrency PG/MySQL |
| AC-1.8 | T10, T11 | handler 400 |
| AC-2.1, 2.2 | T5, T7, T11 | usecase, repo, handler |
| AC-2.3 | T10, T11, T12 | handler 400 for `abc`, `0`, `-1`, overflow (all `{id}` routes) |
| AC-3.1-3.4 | T5, T7, T11 | usecase (page math), repo (order/total/empty), handler 422s, `[]` not null |
| AC-4.1 | T3, T6, T8, T12 | domain, usecase, repo, handler 201 |
| AC-4.2 | T6, T8, T12 | repo ErrRoomNotFound, handler 404 |
| AC-4.3-4.9 | T3, T12 | domain boundaries, handler 422/400 |
| AC-4.10 | T3, T8, T12 | domain UTC normalize, repo round trip, handler `Z` output |
| AC-5.1-5.3 | T3, T8, T9, T12 | domain Overlaps, repo SQLite + PG/MySQL boundary table, handler 409/201 |
| AC-5.4 | T8, T9 | repo |
| AC-5.5 | T9, T14 | integration concurrency (repo and HTTP) on PG + MySQL |
| AC-5.6 | T9 | integration concurrency |
| AC-5.7 | T4, T9, T14 | same suites on both dialects; DB lock only |
| AC-5.8 | T6, T8, T9 | usecase, repo |
| AC-5.9 | T10, T12, T14 | handler problem type/no names; e2e |
| AC-6.1-6.5 | T3, T6, T8, T12 | domain DayRange, repo day query (boundaries, status, other rooms), handler |
| AC-6.6, 6.7 | T3, T6, T12, T13 | domain/usecase tz, handler 422, config default |
| AC-6.8, 6.9 | T6, T8, T12 | repo LEFT JOIN (404 vs []), handler |
| AC-7.1, 7.3-7.6 | T3, T6, T8, T12 | domain rules, usecase precedence, repo conditional update, handler statuses |
| AC-7.2 | T6, T8, T9 | same as AC-5.8 |
| AC-7.7 | T9 | integration race test PG/MySQL |
| NFR (index, budgets, UTC, body limit, logs, healthz) | T4, T7, T8, T10, T13, T14, T15 | query-count tests, config, server tests |

## Key risks
- **R-1:** MySQL REPEATABLE READ snapshot semantics. Mitigated by explicit READ COMMITTED, and verified by the MySQL concurrency test.
- **R-2:** A hot room ties up pool connections while transactions wait for its lock. Bounded by the 3 s lock timeout. Should be measured in the load test.
- **R-3:** The DSN-level lock timeout params (`lock_timeout`, `innodb_lock_wait_timeout`) must be present in every environment. The README and Makefile must include them. Without them, PG waits forever and MySQL waits 50 s.
- **R-4:** MySQL CHECK with `TIMESTAMPDIFF` needs to be verified on 8.4 and MariaDB (T4). The fallback is the domain check plus the range CHECK.
- **R-5:** Drift between the SQL overlap predicate and the domain predicate. Mitigated by a shared boundary table run against all engines.
- **R-6:** SQLite cannot prove locking. CI must run `make test-integration` (docker) for AC-5.5, 5.7 and 7.7.

## Decisions needing user confirmation
- **D-1:** The cancel path is `POST /api/v1/bookings/{id}/cancellation` (API-01 sub-resource). The requirements suggest `/cancel`.
- **D-2:** Add `GET /api/v1/bookings/{id}` (small, 1 query) so the `Location` header of POST bookings resolves (API-05). The alternative is to omit `Location` for bookings.
- **D-3:** AC-2.3: a non-numeric or non-positive id returns **400** on every `{id}` route.
- **D-4:** Lock timeout or exhausted deadlock retries return **503 + Retry-After** (abnormal only; normal contention gets 201/409). The alternative is 409.
- **D-5:** resource-budget overrides: `GET /rooms` = 2, `POST /rooms/{id}/bookings` = 3.
- **D-6:** `booker_name` is visible in the day list and in GET booking (no auth). The alternative is to hide it, but then users cannot find their own bookings to cancel.
- **D-7:** 422 validation takes precedence over 404 for a missing room.
- **D-8:** Cancel uses a conditional UPDATE without a room-row lock. This is still consistent for AC-7.7. The alternative is to lock the room as well, at +1 statement and more contention.
