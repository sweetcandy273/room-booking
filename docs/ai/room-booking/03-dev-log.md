# Dev log: room-booking
## Tasks
| Task | Agent | Status | Files | ACs |
|---|---|---|---|---|
| T1,T2,T3,T4,T13 | go-developer (round 1) | done | see 02-design T1-T4,T13 + testutil/migrate_test.go | AC-1.2-1.5, 4.3-4.10, 5.1-5.3, 6.2-6.7, 7.4-7.6 |
| T10 | go-developer (round 2b) | done | internal/adapter/http/{errors,request,errors_test}.go | AC-1.8, 2.3, 5.9 |
| T5,T6 | go-developer (round 2a) | done | internal/usecase/{room,booking}/* | AC-1.1, 2.1-2.2, 3.1-3.4, 4.1-4.2, 4.7, 6.1-6.9, 7.1-7.6 |
| T11,T12 | go-developer (round 3b) | done | internal/adapter/http/{room,booking}_{dto,handler,handler_test}.go | AC-1.x, 2.x, 3.x, 4.x, 5.1, 5.9, 6.x, 7.x (HTTP) |
| T7,T8,T9 | go-developer (round 3a) | done | internal/adapter/repository/gormrepo/* | AC-1.6-1.7, 2.x, 3.x, 4.2, 5.1-5.8, 6.1-6.8, 7.1, 7.5, 7.7 |
| T14,T15 | go-developer (round 4) | done | server, cmd/api, Dockerfile, README, resource-budget.yaml | AC-5.5, 5.7, 5.9 e2e |
## Reviews
- 2026-11-21 go-reviewer round 1/3: PASS. Required fixes: none. Warnings: (1) lock timeout only in DSN, no code guard, ctx deadline -> 500; (2) Makefile MIGRATE_MYSQL lacks multiStatements=true; (3) MySQL path unverified at runtime. Minor: unchecked Close/Shutdown errs, staticcheck QF1008/ST1023, goroutine leak checks in errors_test/server_test, doc comments.
- 2026-11-21 api-security-auditor: Critical 0 / High 1 (H-1 decompression bomb via Fiber Ctx.Body + GO-2026-6888) / Medium 4 (M-1 no request deadline, M-2 readyz shares pool, M-3 no Content-Type check, M-4 GORM logger leaks PII + breaks JSON logs) / Low 8. govulncheck: brotli + 12 stdlib (fixed go1.26.11). => Gate REJECT (High).
- 2026-11-21 go-reviewer round 2/3: PASS. Required fixes: none. Warnings: W-A 415 on unrouted POST paths untested; W-B context.Canceled unmapped (500) - not reachable today; W-C MySQL lock-timeout branch only string/arith-tested. Minor M-A database.go:29 DSN example innodb_lock_wait_timeout misleading; errcheck in tests.
- 2026-11-21 api-security-auditor round 2: all loop-1 findings closed (H-1 PoC re-run vs server.New: 415 for all CE variants, 0 alloc). govulncheck clean. New: Low N-1 CL+TE accepted by fasthttp (ingress, delivery); Info N-2 context.Canceled->500; N-3 ErrorHandler logs lack request_id; N-4 zone cache cap 512 < ~600 IANA names.
- 2026-11-21 go-reviewer round 3/3: PASS, no required fixes; golangci-lint 0. Minor: server.go:111 comment for ignored SendStatus err.
- 2026-11-21 go-reviewer QA-fix round 1/3: PASS (F-2 root cause verified in gorm source; logger wrapper OK). Warning: TestQA_SQLPerRequest red pending F-1. Minor: qa_load test dead QA_NOPREP branch + hard-coded ids, stale janitor comment, MySQL no stmt cache note. Perf claim source: go-developer throwaway PG bench (CreateBooking ~255k vs ~476k ns/op).
## Fix loops
## Verification
- 2026-11-21 round 1 (orchestrator): gofmt clean; build/vet/vet -tags integration ok; go test -race ok (domain, config, testutil).
- 2026-11-21 PG migrations up/down/up OK on throwaway local PG cluster (127.0.0.1:55432, scratchpad). MySQL not available locally (no Docker).
- 2026-11-21 round 2 (orchestrator): gofmt clean; build/vet ok; go test -race ok all packages.
- 2026-11-21 round 3 (orchestrator): all unit tests -race ok; integration -tags integration on temp PG ok (concurrency, schema, lock-timeout); MySQL/MariaDB skipped (no engine).
- 2026-11-21 round 4 (orchestrator): Makefile test-integration += -p 1 (glue fix). gofmt/build/vet/vet-integration ok; unit -race ok; integration -p 1 on temp PG ok all packages.
- loop 1: H-1, M-1..M-4, L-1..L-4, L-8, reviewer W1/W2, minors -> go-developer (handle-review). L-5/L-6/L-7 -> delivery phase. Cancel token (accepted-by-design weakness) -> ask user.
- loop 1 result: all 13 items fixed (none pushed back) + extras (DayRange year 9999 guard, fasthttp goroutine allowlist, flaky 413 test fix, compress v1.20.2). Booking Create statements: SQLite 3 / PG 4 / MySQL 5 (in-code lock timeout). Orchestrator verified: gofmt/build/vet/vet-integration ok, unit -race ok, PG integration -p 1 ok (no lock_timeout in DSN).
- loop 2 (polish, non-blocking): W-A, W-B/N-2, W-C, M-A, N-3, N-4, test errcheck -> go-developer.
- 2026-11-21 QA loop 1 FAIL: F-1 POST booking 4 stmts on PG vs budget 3 (SET LOCAL lock_timeout); F-2 cold-start stall, hypothesis PrepareStmt prepare-on-pool under exhausted pool -> go-developer via go-debug; F-3 test fixed by QA; F-4 dup-name 409 logged at ERROR -> go-developer.
- QA loop 1 fix: F-2 root cause confirmed (gorm PreparedStmtDB global RWMutex + pool-level prepare for non-tx reads while all conns held by txs; goroutine dump in scratchpad/f2). Fix PrepareStmt:false (also faster on PG). Regression TestColdStart_HotRoomWithMixedTrafficLoop: failed before, 100 rounds 0 stalls after; binary cold-start 20/20 no stall. F-4 quietExpected logger. Orchestrator verified: all green except TestQA_SQLPerRequest (pending F-1 user decision).
- 2026-11-21 F-1 resolution (user approved): booking create budget per dialect PG 4 / MySQL 5 / SQLite 3 (resource-budget.yaml, 02-design.md, TestQA_SQLPerRequest dialect-aware); cancel_token NOT added (README limitation). QA load test cleaned (no hard-coded room ids, QA_NOPREP removed); stale PrepareStmt comment fixed; server.go SendStatus ignore commented; README MySQL notes + auth limitation.

### QA-fix review round 2/3 (F-1 budget + cleanup) - go-reviewer: PASS
- Automated: gofmt, build, vet (+integration), race tests, PG integration -p 1 all OK; golangci-lint 0.
- Minor applied by orchestrator: QF1008 cold_start_integration_test.go:38 (`db.Config.PrepareStmt` -> `db.PrepareStmt`).
- Minor noted: QA test budget map indexed by DriverPostgres (PG-only test).

## Group 2 follow-ups (2026-11-24, user: "ทำกลุ่มนี้เลย ใช้ agent ทำ")
- qa-sit-tester: AC-5.7 multi-replica on PG PASS (2 binaries, 25x40 overlapping -> 1x201/39x409 each round; 40 non-overlapping all 201; 20 cancel-vs-rebook rounds; 0 overlapping active pairs, orchestrator re-checked via SQL). Report in 04-test-report.md.
- delivery-engineer: .github/workflows/ci.yml (lint-test, integration with postgres:17/mysql:8.4/mariadb:11, k8s, docker), .gitignore +.claude/, README CI section, .golangci.yml. Workflow never executed (no GitHub run yet).
- go-developer: web UI cancel dialog keeps open with inline error on 403/422; encodeURIComponent ids; no refetch on room select. Orchestrator browser-checked.
- go-developer: internal/testutil/budget.go reads resource-budget.yaml; TestQA_SQLPerRequest uses it (negative check: PG budget 3 -> FAIL). gopkg.in/yaml.v3 direct (test-only, not linked into binary).
- orchestrator: 05-release-notes.md N-2..N-4 marked fixed (verified in code); CI postgres image 16 -> 17 to match compose.
- go-reviewer: round 1 REJECT (CI golangci-lint v2.5.0 built with Go 1.25; kubeconform into root-owned dir; govulncheck@latest) -> fixed -> round 2 PASS.
- Orchestrator verification: gofmt clean, build/vet(+integration) OK, race tests 11 pkgs OK, PG integration 11 pkgs OK, golangci-lint 0 issues, ci.yml parses.
