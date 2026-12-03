# Brief: room-booking

## Request (verbatim)
ช่วยทำระบบจองห้องประชุม เป็น REST API
- ห้อง: สร้าง, ดู, list (ชื่อห้อง, จำนวนที่นั่ง)
- การจอง: จองห้องตามช่วงเวลา (เริ่ม-จบ), ดูการจองของห้องในวันที่เลือก, ยกเลิกการจอง
- ห้ามจองเวลาซ้อนกันในห้องเดียวกัน แม้มีคนกดจองพร้อมกัน
- จองได้ทีละ 15 นาทีขึ้นไป ไม่เกิน 4 ชั่วโมง และห้ามจองย้อนหลัง
- ใช้ PostgreSQL แต่ต้องรองรับ MySQL ด้วย
- ยังไม่ต้องมีระบบ login (ส่งชื่อคนจองมาใน request)

## Context
- Repo: /Users/sweetcandy/works/room-booking — new/empty, only go.mod (`module example.com/roombooking`, go 1.26.5).
- Go 1.26.5 installed (darwin/arm64).

## Conventions
- Architecture: go-clean-arch layout (new project). Reference: ~/.claude/skills/go-clean-arch/example/
  - cmd/api/main.go (wiring only)
  - internal/domain/ (entities, validation, domain errors; no external imports)
  - internal/usecase/<feature>/ (service, port.go with Repository interface)
  - internal/adapter/http/ (Fiber handlers, DTOs, RFC 9457 errors)
  - internal/adapter/repository/gormrepo/ (GORM models + repos, portable SQL)
  - internal/infrastructure/{database,server,config}/
  - internal/testutil/ (already copied: query counter, goroutine leak check)
  - migrations/{postgres,mysql}/ versioned SQL per dialect
  - resource-budget.yaml (already copied, root)
- Stack: Fiber v2, GORM, drivers postgres + mysql, sqlite for repo unit tests.
- DB: PostgreSQL primary, MySQL/MariaDB must work. Migrations: plain versioned SQL per dialect (mirror example).
- Deploy: Docker + docker-compose (Postgres + MySQL), K8s manifests in delivery phase.
- Example endpoint to mirror: example/internal/adapter/http/product_handler.go
- Rule skills: go-clean-arch (CA), gorm-optimize (DB), api-design (API), go-unit-test (UT).

## Decisions log
- 2026-11-21 - Empty repo -> go-clean-arch layout; skipped go-explorer (nothing to map) - orchestrator
- 2026-11-21 - Gate 1 approved by user ("อนุมัติ ใช้ค่า default"): OQ-1 Asia/Bangkok default tz (env DEFAULT_TZ, `tz` param overrides); OQ-2 cancel requires matching booker_name case-insensitive else 403; OQ-3 in-progress cancellable, finished -> 409 - user
- 2026-11-21 - Orchestrator reviewed 02-design.md: all ACs traced to tasks (ranges), 15 tasks in 7 parallel groups, no destructive up-migration - orchestrator
- 2026-11-21 - Gate 2 approved by user ("อนุมัติ"), incl. D-1..D-8 as proposed - user
- 2026-11-21 - F-1 approved by user ("อนุมัติทั้งสองข้อ" = option ก): POST /api/v1/rooms/{id}/bookings budget = 4 statements on PostgreSQL (SET LOCAL lock_timeout + FOR UPDATE + overlap + INSERT), 5 on MySQL (SET SESSION timeout + FOR UPDATE + overlap + INSERT + reset), 3 on SQLite; in-code lock timeout kept - user
- 2026-11-21 - cancel_token NOT added (option ก): cancellation stays name-based (no auth); limitation documented in README - user
