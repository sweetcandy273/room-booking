# Test report: room-booking

## Overall result after loop 2: PASS (PostgreSQL and SQLite). MySQL/MariaDB not run.

Loop 1 result was FAIL (F-1, F-2). Loop 2 section first, loop-1 report kept unchanged below it for history.

# Loop 2 (final, 2026-11-21)

Environment: throwaway PostgreSQL 127.0.0.1:55432 (databases `roombooking_test` for integration, `roombooking_qa` for e2e/load, about 1.6M bookings from loop 1), Go darwin/arm64, no Docker, no MySQL/MariaDB. No production code changed. No test code changed in loop 2. Nothing committed. Raw outputs: `/private/tmp/claude-501/-Users-sweetcandy--claude-spares-spare-R7OUTC/f0472f6c-0dc5-4ed7-922f-b096ed7c8d2d/scratchpad/qa2/`.

## Result: PASS

| Finding | Loop-2 verdict | Evidence |
|---|---|---|
| F-1 booking create statements vs budget | FIXED, PASS | PG 4/4 (budget PG 4 / MySQL 5 / SQLite 3 in `resource-budget.yaml`), all other endpoints within budget; `TestQA_SQLPerRequest` green |
| F-2 cold-start pool stall | FIXED, PASS | 40/40 fresh-binary cold starts (alternating overlap/distinct, 50 hot workers + 150 rps mixed) with 0 stalls and 0 5xx; Go regression test x4 green |
| F-3 zone cache test not repeatable | FIXED, PASS | `go test ./... -race -count=3 -shuffle=on` green |
| F-4 409 logged at ERROR | FIXED, PASS | e2e server log: 3,689 lines, 0 ERROR, 0 "duplicated key" (loop 1: 85 ERROR lines); 143 x 409 logged at INFO |

No new failures. Known limitations that remain (not blockers): see "Observations".

## Commands run and results (loop 2)

```
gofmt -l .                                  -> empty
go vet ./... && go vet -tags=integration ./...  -> VET_OK
go test ./... -race -count=3 -shuffle=on    -> ok x10 packages (cmd/api, adapter/http, gormrepo, domain, config, database, server, testutil, usecase/booking, usecase/room)
TEST_PG_DSN=... go test -tags=integration ./... -p 1 -race -count=1
  -> ok x10 packages; -v counts: 569 PASS lines (tests + subtests), 0 FAIL, 23 SKIP (all mysql/mariadb guards)
go test -tags=integration ./cmd/api -run TestQA_SQLPerRequest -count=1 -v  -> PASS
go test ./internal/adapter/http -race -count=1 -v -> 144 PASS (contract tests), 0 FAIL
e2e on the real binary (PG), 2 runs: ok 51.6 s and ok 59.3 s, 53 PASS, 0 FAIL, 0 SKIP each
```

## Traceability

Unchanged from loop 1 (table below under "Loop 1"): every AC was re-run through the same suites (unit, 144 contract tests, 569 PG integration pass lines, 53 e2e cases x2) with no regression. AC status in loop 2: all PASS on PostgreSQL except AC-5.7 (PARTIAL: PG half PASS, MySQL/MariaDB and multi-replica halves not run). AC-3.4, AC-4.7 are unit-level only (see Not covered).

## API test (loop 2)

- Contract (handler + real error handler): 144 PASS. Statuses per endpoint as in loop 1: POST /rooms 201/400/409/413/422/500; GET /rooms 200/422/503; GET /rooms/{id} 200/400/404; POST /rooms/{id}/bookings 201/400/404/409/413/422/503/500; GET /rooms/{id}/bookings 200/400/404/422; GET /bookings/{id} 200/400/404; POST /bookings/{id}/cancellation 200/400/403/404/409/413/422/503; middleware 415, 5 s timeout -> 503.
- E2E PG on the real binary: 53 cases, both runs ok. Server log of the run: 200 x2986, 201 x319, 400 x36, 403 x4, 404 x12, 405 x2, 409 x143, 415 x4, 422 x82; no 5xx.
- E2E MySQL: not run.

## Resource test (loop 2)

### 1. SQL per request (real PG, whole stack) vs `resource-budget.yaml`

| Request | Actual / budget | Verdict |
|---|---|---|
| POST /rooms 201 / 409 | 1 / 2 | OK |
| POST /rooms 422 | 0 / 0 | OK |
| GET /rooms | 2 / 2 | OK |
| GET /rooms/{id} 200 and 404 | 1 / 1 | OK |
| POST /rooms/{id}/bookings 201 | **4 / 4 (PG)** | OK (was 4/3) |
| POST /rooms/{id}/bookings 409 | 3 / 4 | OK |
| POST /rooms/{id}/bookings 404 | 2 / 4 | OK |
| POST /rooms/{id}/bookings 422 | 0 / 0 | OK |
| GET /rooms/{id}/bookings?date | 1 / 1 | OK |
| GET /bookings/{id} | 1 / 1 | OK |
| POST /bookings/{id}/cancellation 200 / repeat | 2 / 3, 1 / 3 | OK |
| GET /readyz | 0 / 0 | OK |

MySQL (expected 5 on booking create) and SQLite 3 via full stack: not measured here (SQLite covered by the repo unit test `statementBudget`).

### 2. Benchmarks vs loop-1 baseline (`go test ./cmd/api ./internal/domain -run='^$' -bench=. -benchmem -count=6`, medians; benchstat is not installed, medians computed by script)

| Benchmark | loop 1 ns/op | loop 2 ns/op | delta | B/op | allocs/op |
|---|---|---|---|---|---|
| HTTP_GetRoom | 30,985 | 30,673 | -1.0% | 20,896 -> 20,916 (+0.1%) | 167 -> 167 |
| HTTP_CreateBooking | 65,512 | 68,698 | +4.9% | 40,413 -> 40,495 (+0.2%) | 392 -> 393 (+0.3%) |
| HTTP_ListDay | 147,915 | 143,061 | -3.3% | 63,914 -> 63,622 | 712 -> 712 |
| NewBooking | 126.2 | 112.9 | -10.5% (faster) | 24 | 1 |
| NewRoom | 58.9 | 51.4 | -12.7% (faster) | 32 | 2 |
| DayRange | 60.3 | 54.0 | -10.4% (faster) | 0 | 0 |
| Overlaps | 9.5 | 8.8 | -7.9% | 0 | 0 |

Budget (ns 10%, allocs 10%, bytes 15%): no regression. Worst is CreateBooking +4.9% ns, within the budget and within normal laptop noise (SQLite in-memory, framework cost only). Note these benchmarks do not measure PG, where the PrepareStmt=false change is claimed faster by the developer (not verified by QA).

### 3. Goroutine leaks
`testutil.CheckGoroutineLeak` in `cmd/api/main_test.go` and the whole-stack request test (`TestQA_SQLPerRequest`, 14 requests on real PG): pass, tolerance 0. `TestIntegration_LockTimeoutDoesNotLeak` pass. `-race -count=3 -shuffle=on` stable.

### 4. F-2 cold-start re-verification
- Binary cold start + load, the scenario that stalled in loop 1: for each of 40 iterations kill the API, start a fresh binary, immediately run 50 closed-loop hot-room writers (alternating `overlap` and `distinct` modes) plus 150 rps mixed traffic for 8 s against PG with pool 25. Result: 40/40 `PASS`, 40/40 `5xx_or_transport_errors=0 error_rate=0.000%`, hot-create p95 11.5-14.0 ms, mixed p99 at most 20.0 ms, 60k-73k requests per iteration. Loop 1 saw about 6 stalls in about 40 cold starts. (The single "503" grep hit was the digits inside `409:50339`, not a status.) Log: `qa2/cold.log`.
- Go regression `TestColdStart_BookingWritersDoNotStall` (pool 1/4/25), `TestColdStart_ReadsOnOneConnection`, `TestColdStart_HotRoomWithMixedTrafficLoop` (4.7 s): pass with `-race`, and 3 more repeats pass (2.8-3.1 s each).
- Caveat: the loop-1 stalls could not be reproduced reliably even then (some overlapped with PG checkpoint after bulk load), so 40/40 is strong but not proof; the developer's root cause (gorm PreparedStmtDB global lock) and a failing-before/passing-after regression test make it credible.

### 5. Load test, 30 s at 200 rps, PG, pool 25 (`QA_LOAD=1`, `cmd/api/qa_load_integration_test.go`)
Mix: 30% get room, 10% list rooms, 30% day list, 30% create booking (1/6 cancelled). The test now creates its own 200 rooms through the API, so unlike loop 1 the day-list reads hit empty rooms (reads are cheaper than loop 1; DB still holds 1.6M bookings so overlap-check indexes are realistic). Budget: p95 50 ms, p99 150 ms, errors 0.1%, RSS 150 MB, pool wait_count about 0.

| Scenario | requests | MIXED p95 / p99 / max | 5xx + transport errors | RSS max | PG conns max | pool wait_count |
|---|---|---|---|---|---|---|
| Mixed only, external binary | 6,296 | 1.7 / 2.3 / 5.9 ms | 0 (0.000%) | 25 MB | 2 | n/a (external); in-process run: 0 |
| Mixed only, in-process | 6,321 | 2.0 / 2.5 / 4.5 ms | 0 | n/a | n/a | 0 |
| Mixed + 20 hot workers, external | 263,773 (257,471 hot: 2x201, rest 409) | 0.6 / 0.9 / 15.0 ms | 0 | 34 MB | 24 | in-process: 0 |
| Mixed + 20 hot workers, in-process | 291,410 | 0.6 / 0.8 / 9.9 ms | 0 | n/a | n/a | 0 |
| Mixed + 50 hot workers (about 70x NFR), external | 266,173 | 10.9 / 17.0 / 36.6 ms (hot p95 12.0 ms) | 0 | 38 MB | 26 | n/a |
| Mixed + 50 hot workers, in-process | 307,928 | 9.3 / 13.9 / 30.2 ms | 0 | n/a | n/a | **308,835** (cumulative wait 12 m 38 s) |

Verdict vs budget: p95, p99, error rate, RSS: PASS in every scenario. Pool `wait_count about 0`: PASS for the normal mix and for 20 hot workers; with 50 closed-loop hot workers on one room the 25-connection pool is saturated by row-lock waiters (design risk R-2), latency and errors stay inside budget. Same as loop 1 (117,821 there). Reported as an observation, not a failure, because that load is about 70x the stated NFR of 50 rps on one room; the budget's literal "pool not exhausted" does not hold in that stress case.

## Multi-replica (AC-5.7)

Verdict: PASS on PostgreSQL. MySQL/MariaDB multi-replica remains not covered (no MySQL engine available).

Method: throwaway PostgreSQL at 127.0.0.1:55432, fresh database `roombooking_replica`, schema from `migrations/postgres/0001_init.up.sql`. Binary built with `go build ./cmd/api`; two separate OS processes (`DB_DRIVER=postgres`, same DSN) on 127.0.0.1:18081 and 127.0.0.1:18082, both ready on `/readyz`. A Go load client fires all requests of a round at the same instant (start barrier), alternating base URLs (even index -> 18081, odd -> 18082); request times are RFC3339 with a +07:00 offset. Nothing in the repo was changed. Script: `/private/tmp/claude-501/-Users-sweetcandy--claude-spares-spare-R7OUTC/f0472f6c-0dc5-4ed7-922f-b096ed7c8d2d/scratchpad/replica/load/main.go`, raw output: `.../replica/run.out`.

| Scenario | Rounds | Result per round | Expected | Status |
|---|---|---|---|---|
| A: 40 concurrent POSTs, identical 1h window, new future day each round | 25 | every round 1x201 + 39x409 | 1x201, 39x409, no 5xx | PASS |
| A2: 40 concurrent POSTs, 4 staggered start offsets (15 min) that all overlap each other | 1 | 1x201 + 39x409 | same | PASS |
| B: 40 concurrent non-overlapping consecutive 1h bookings across both replicas | 1 | 40x201 | all 201 | PASS |
| C: cancel (via replica 2) racing 20 rebooks of the same window (alternating replicas), after seeding the original booking | 20 | every round cancel=200, rebooks 1x201 + 19x409 | cancel 200, at most one rebook 201, no 5xx | PASS |

No 5xx or transport errors in any round (the load client flags >=500; the only flags printed were an artifact of the script tagging cancel responses as 1200, and each carried a correct 200 cancelled body). In C the cancel always committed before the rebook that won, so the "rebook loses with 409 while original still active" interleaving was not observed on the cancel side; the invariant check below still covers every outcome.

DB invariant after all rounds (room 2, 106 bookings: 86 active, 20 cancelled; 86 = 25 + 1 + 40 + 20):

```
SELECT count(*) AS overlapping_active_pairs FROM bookings a JOIN bookings b
  ON a.room_id=b.room_id AND a.id<b.id AND a.status='active' AND b.status='active'
 AND a.start_at<b.end_at AND b.start_at<a.end_at;
 overlapping_active_pairs = 0
```

Conclusion: overlap exclusion holds across two API processes sharing one PostgreSQL database with no app-level lock or in-memory state. Both instances were stopped afterwards (only the PIDs started here).

Re-run: create the DB and apply the migration with psql, build, start two instances on 18081/18082 with the env above, then `cd <scratchpad>/replica/load && go run .`.

## Observations (non-blocking, no change needed for PASS)
1. Pool saturation under extreme single-room contention (R-2) remains by design. Mitigation to consider in delivery: per-room admission limit or smaller lock timeout; not required by the NFR.
2. `TestQA_SQLPerRequest` hard-codes the PG budget (4) instead of reading `resource-budget.yaml`; if the YAML changes the test will not notice. Reviewer already noted this.
3. Load test day-list reads empty rooms since the hard-coded seeded ids were removed; read-path load is lighter than loop 1. EXPLAIN evidence from loop 1 (0.06 ms overlap, 0.13 ms day list at 100k bookings) still stands; schema/queries unchanged.
4. gorm `PrepareStmt` janitor goroutines note from loop 1 no longer applies (PrepareStmt now false).

## Not run / not covered (loop 2)

| What | Why | Manual steps |
|---|---|---|
| All MySQL/MariaDB checks: AC-5.7 MySQL half; AC-1.7, 5.5, 5.6, 7.7 on MySQL; e2e on MySQL; MySQL SQL count (expect 5 on booking create: SET SESSION timeout, FOR UPDATE, overlap, INSERT, reset); MySQL EXPLAIN; MySQL load; 23 skipped integration subtests | no MySQL engine, Docker not allowed | `cd /Users/sweetcandy/works/room-booking && docker compose up -d --wait postgres mysql && make test-integration` (needs `PG_DSN`/`MYSQL_DSN` defaults in Makefile). MariaDB: also `docker compose --profile mariadb up -d --wait mariadb`. Equivalent explicit form: `TEST_PG_DSN='host=localhost user=roombooking password=roombooking dbname=roombooking port=5432 sslmode=disable TimeZone=UTC' TEST_MYSQL_DSN='roombooking:roombooking@tcp(localhost:3306)/roombooking?parseTime=true&loc=UTC&charset=utf8mb4&time_zone=%27%2B00%3A00%27' TEST_MARIADB_DSN='roombooking:roombooking@tcp(localhost:3307)/roombooking?parseTime=true&loc=UTC&charset=utf8mb4&time_zone=%27%2B00%3A00%27' go test -tags=integration ./... -p 1 -race -count=1`. Then `make migrate-mysql`, `make run-mysql`, and in another shell `BASE_URL=http://localhost:8080 go test -tags=e2e ./test/e2e/ -count=1 -v` (PG-only tests skip; for AC-7.6 seed a past booking by hand: `INSERT INTO bookings (...) start_at = UTC_TIMESTAMP() - INTERVAL 3 HOUR ...`). Run `TestQA_SQLPerRequest` with the DSN switched to MySQL and the budget 5; `EXPLAIN` the overlap and day-list queries; load: `QA_LOAD=1 QA_LOAD_URL=http://localhost:8080 QA_HOT=20 QA_RATE=200 QA_DURATION=30s go test -tags=integration ./cmd/api -run TestQA_Load -count=1 -v` |
| AC-5.7 multiple API replicas on MySQL/MariaDB (PostgreSQL done, see Multi-replica section) | needs two instances + MySQL | start two binaries (8080/8081, same DB), fire the 40-way concurrent booking from `TestOverlap_ConcurrentSameRoom` alternating base URLs; expect 1x201 and 39x409 |
| AC-3.4 empty list at e2e level | shared e2e DB is never empty | covered by unit/repo tests; manual: `TRUNCATE rooms CASCADE` on a throwaway DB, then `curl /api/v1/rooms` |
| AC-4.7 start exactly == now | needs fixed clock | unit tests with injected clock |
| `/readyz` 503 with DB down at e2e level | would stop the DB | unit tests cover; manual: stop PG, `curl -i /readyz` |
| Docker image build, compose stack, K8s manifests | no Docker; delivery phase | `docker build .`, `docker compose up -d --wait` |
| Load and cold-start on MySQL | no engine | repeat section 4 and 5 against MySQL |

## How to re-run (loop 2)

```bash
cd /Users/sweetcandy/works/room-booking
export TEST_PG_DSN="host=127.0.0.1 port=55432 user=postgres dbname=roombooking_test sslmode=disable TimeZone=UTC"
gofmt -l . ; go vet ./... && go vet -tags=integration ./...
go test ./... -race -count=3 -shuffle=on
go test -tags=integration ./... -p 1 -race -count=1
go test -tags=integration ./cmd/api -run TestQA_SQLPerRequest -count=1 -v
go test ./cmd/api ./internal/domain -run='^$' -bench=. -benchmem -count=6
# e2e: roombooking_qa must be migrated (migrations/postgres/0001_init.up.sql)
go build -o /tmp/api ./cmd/api
DB_DRIVER=postgres DB_DSN="host=127.0.0.1 port=55432 user=postgres dbname=roombooking_qa sslmode=disable TimeZone=UTC" HTTP_ADDR=127.0.0.1:18080 /tmp/api &
BASE_URL=http://127.0.0.1:18080 E2E_PG_DSN="host=127.0.0.1 port=55432 user=postgres dbname=roombooking_qa sslmode=disable" go test -tags=e2e ./test/e2e/ -count=1 -v
# load (external binary; add QA_PG_DSN and omit QA_LOAD_URL for in-process with pool stats)
QA_LOAD=1 QA_LOAD_URL=http://127.0.0.1:18080 QA_HOT=20 QA_HOT_MODE=overlap QA_RATE=200 QA_DURATION=30s go test -tags=integration ./cmd/api -run TestQA_Load -count=1 -v
# cold-start loop: scratchpad/qa2/cold.sh (kill, start fresh binary, 50 hot workers + 150 rps for 8 s, x40)
```

---

# Loop 1 (history, superseded by loop 2 above)


Run date: 2026-11-21. Environment: throwaway local PostgreSQL 127.0.0.1:55432 (databases `roombooking_qa`, `roombooking_test`), Go 1.26.11 darwin/arm64, no Docker, no MySQL/MariaDB.

## Result (loop 1): FAIL

Functionally every AC that could run on PostgreSQL passed. FAIL reasons: (1) budget violation: `POST /api/v1/rooms/{id}/bookings` ran 4 counted SQL statements on PostgreSQL vs override 3 (extra `SET LOCAL lock_timeout`); (2) intermittent stall under extreme hot-room load plus cold start (F-2). MySQL/MariaDB could not be run.

## Traceability

Legend: U = unit (domain/usecase/repo on SQLite), C = handler contract test (`internal/adapter/http`), I = integration on PG (`-tags=integration`), E = black-box e2e on PG (`test/e2e/e2e_test.go`).

| AC | Test(s) | Status |
|---|---|---|
| 1.1 | E TestRooms_Create; C TestRoomHandler/create_returns_201_with_Location; U room service | PASS |
| 1.2 | E TestRooms_Create (name with spaces returned trimmed); U domain room_test | PASS |
| 1.3 | E TestRooms_CreateValidation (empty, blank, 101 runes, 100 accepted); U domain | PASS |
| 1.4 | E TestRooms_CreateValidation (0, -5, 1001; 1 and 1000 accepted); U domain | PASS |
| 1.5 | E (string -> 400, 10.5 -> 400, missing -> 422 on `capacity`); C | PASS |
| 1.6 | E TestRooms_Create (lower-case and " UPPER " -> 409 `/problems/room-name-taken`); I room repo | PASS |
| 1.7 | E TestRooms_ConcurrentSameName (20 parallel: 1x201, 19x409); I TestConcurrency_Integration | PASS |
| 1.8 | E (invalid JSON, unknown field, trailing data -> 400); C | PASS |
| 2.1 / 2.2 | E TestRooms_Get; I; U | PASS |
| 2.3 | E TestRooms_Get (abc, 0, -1, overflow, 1.5 -> 400 with field `id`); also bookings, cancel, list routes | PASS |
| 3.1 | E TestRooms_List (default 20, meta, order by name asc, no duplicates over a full walk, count == total); U | PASS |
| 3.2 | E (page beyond end -> 200 `"data":[]` with real total); U service | PASS |
| 3.3 | E (page_size 101/0/x, page 0/abc/-1 -> 422); C | PASS |
| 3.4 | U repo/service (empty table). Not e2e: the e2e DB is never empty | PASS (U) |
| 4.1 | E TestBookings_CreateHappy (+07:00 input, all fields, Location, GET resolves it) | PASS |
| 4.2 | E (unknown room 404); I | PASS |
| 4.3 | E (no offset, not RFC 3339 -> 422 on field; number -> 400) | PASS |
| 4.4 | E (end == start, end < start -> 422) | PASS |
| 4.5 | E (14m59s, 14m -> 422; exactly 15m -> 201) | PASS |
| 4.6 | E (4h00m01s, 4h01m -> 422; exactly 4h -> 201) | PASS |
| 4.7 | E (start in past, past via +14:00 offset -> 422; next minute accepted). "start == now exactly" is U only | PASS |
| 4.8 | E (seconds on start/end, sub-second -> 422; 09:07-09:22 accepted) | PASS |
| 4.9 | E (empty, blank, 101 -> 422; 100 accepted; " Somchai " stored trimmed) | PASS |
| 4.10 | E (+07:00 in, `Z` out; DB row read back via pgx equals the UTC instant) | PASS |
| 5.1 | E TestOverlap_Matrix (09:30-10:30 -> 409 `/problems/booking-conflict`) | PASS |
| 5.2 | E (08:30-09:30, 09:15-09:45, 08:00-11:00, identical -> 409) | PASS |
| 5.3 | E (10:00-11:00 and 08:00-09:00 -> 201) | PASS |
| 5.4 | E (other room, same slot -> 201) | PASS |
| 5.5 | E TestOverlap_ConcurrentSameRoom (40 parallel: exactly 1x201, 39x409); I TestAPI_ConcurrentSameSlot, TestConcurrency_Integration; load hot room | PASS |
| 5.6 | E TestOverlap_ConcurrentBackToBack (24 back-to-back slots, all 201); I | PASS |
| 5.7 | PostgreSQL half PASS (E + I). Multi-replica on PostgreSQL PASS (see "Multi-replica (AC-5.7)"). MySQL/MariaDB half not run | PARTIAL (MySQL half not covered) |
| 5.8 | E TestCancel (cancel then re-book same slot -> 201); I | PASS |
| 5.9 | E (409 type differs from room-name-taken, body never contains the other booker's name); C | PASS |
| 6.1 | E TestList_Day (ordered by start, only that day, only that room) | PASS |
| 6.2 | E (23:30-00:30 booking listed on day D and D+1) | PASS |
| 6.3 | E (booking ending exactly 00:00 and starting exactly 24:00 not listed) | PASS |
| 6.4 | E (cancelled hidden by default, shown with `include_cancelled=true`) | PASS |
| 6.5 | E (other room's booking not listed) | PASS |
| 6.6 | E TestList_Errors (missing, 2026-13-01, 01/12/2026, 2026-12-1, abc, bad include_cancelled -> 422) | PASS |
| 6.7 | E (tz=Asia/Bangkok boundaries, tz=Foo/Bar, Local, empty -> 422; default tz Bangkok) | PASS |
| 6.8 | E (unknown room 404; empty room `"data":[]`) | PASS |
| 6.9 | E (date 2001-01-01 -> 200) | PASS |
| 7.1 | E TestCancel (case-insensitive trimmed name, 200, cancelled_at set, row kept); TestCancel_InProgress | PASS |
| 7.2 | E (another booker re-books freed slot) | PASS |
| 7.3 | E (404) | PASS |
| 7.4 | E (403 `/problems/booker-mismatch`, booking stays active; empty/missing name -> 422) | PASS |
| 7.5 | E (second cancel 200, `cancelled_at` identical) | PASS |
| 7.6 | E TestCancel_EndedBookingIs409 (past booking seeded via SQL; 409 `/problems/booking-ended`) | PASS |
| 7.7 | E TestCancelRebookRace (25 rounds); I TestConcurrency_Integration | PASS |

## API test (loop 1)

PASS on PostgreSQL; MySQL not run. 144 contract tests; 19 top-level e2e tests (about 53 cases), both runs ok; no 5xx in server log; MySQL integration suites SKIPPED by guards (16 skips).

## Resource test (loop 1): FAIL

SQL per request: all within budget except POST booking 201 = 4 vs 3 (`SET LOCAL lock_timeout`, `gormrepo/tx.go` `applyLockTimeout`). EXPLAIN on PG with 100,377 bookings: overlap check Index Only Scan 0.06 ms, day list 0.13 ms, rooms list 0.045 ms, no seq scans. Baseline benchmarks (ns/op, B/op, allocs/op): HTTP_GetRoom ~31,000/20,900/167; HTTP_CreateBooking ~65,500/40,400/392; HTTP_ListDay ~148,000/64,000/712; NewBooking ~126/24/1; NewRoom ~59/32/2; DayRange ~60/0/0; Overlaps ~9.5/0/0. Load (200 rps, 100k bookings): mixed p95 1.4 ms, p99 1.7-1.9 ms, 0 errors, RSS 27-39 MB; with 50 hot workers pool wait_count 117,821 but latency in budget; cold-start stalls observed (F-2).

## Failures (loop 1)

- F-1 (budget, Medium): POST booking 4 statements on PG vs budget 3. Resolved by user approval of PG 4 / MySQL 5 / SQLite 3; verified in loop 2.
- F-2 (Medium, intermittent): 503 stall under cold start plus 50 hot-room writers (all 25 pool connections `idle in transaction`). Root cause per developer: gorm PreparedStmtDB global lock plus pool-level prepare while all connections held by transactions; fixed with `PrepareStmt:false`; verified in loop 2.
- F-3 (Low, test defect, fixed by QA in test code): `TestLoadZone_IsCached` failed with `-count>1` (`internal/usecase/booking/zone_test.go:44`); cache reset added.
- F-4 (Low, observability): expected 409 logged at ERROR; fixed by developer (`quietExpected` logger), verified in loop 2.

## Files added or changed by QA (no production code changed, nothing committed)
- Added `test/e2e/e2e_test.go` (tag `e2e`)
- Added `cmd/api/qa_resource_integration_test.go`, `cmd/api/qa_load_integration_test.go` (tag `integration`; load needs `QA_LOAD=1`)
- Added `cmd/api/bench_test.go`, `internal/domain/bench_test.go`
- Changed `internal/usecase/booking/zone_test.go` (cache reset, F-3)
