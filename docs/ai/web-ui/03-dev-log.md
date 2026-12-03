# Dev log: web-ui

## 2026-11-21 - go-developer
- Added `internal/adapter/web` (go:embed `static/`, `Handler.Register`, explicit content types, ETag, `Cache-Control: no-cache`, strict CSP on UI responses only). No new dependency.
- `server.Options.RootRoutes []Registrar` mounts root routes without the /api/v1 guards; wired in `cmd/api/main.go` buildApp.
- UI: index.html + app.css + app.js (no inline code), Thai labels, light/dark, mobile layout, timeline 08-20 expanding for outside bookings, toasts per problem type, cancel via `<dialog>`, all data through textContent.
- Assumption: tz is fixed to Asia/Bangkok in the UI (read-only field); offsets are computed generically with Intl.
- Room JSON field is `capacity` (label "จำนวนที่นั่ง").
- Tests: web handler tests (content types, CSP, 404, traversal, ETag/304, no inline code), server RootRoutes test (guards unchanged), buildApp wiring (`/` 200, `/nope` 404).
- Checks: gofmt, build, vet (+integration tag), test -race, golangci-lint (0 issues), archcheck OK. JS not executed in a browser (node --check and time-helper smoke only).

## Review gate round 1/3 - go-reviewer: PASS (no required fixes)
Minors: panic in NewHandler on embed defect (justified); cancel dialog closes on 403; roomId not encodeURIComponent (numeric); extra GET /rooms on select.

## Orchestrator browser check (2026-11-21, local PG db roombooking_demo, :8080)
Create room OK; select room -> timeline; book 10:00-11:30 -> 201, shown on timeline + list; overlapping 10:30-11:00 -> toast "ช่วงเวลานี้มีคนจองแล้ว" (409); cancel as "Bob" -> 403 toast; cancel as "aum" -> 200, shown struck-through with include_cancelled. Console: only the expected 409/403 resource errors. Mobile 375px: single column, no horizontal scroll.
