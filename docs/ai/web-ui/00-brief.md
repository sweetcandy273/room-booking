# Brief: web-ui
## Request (user, 2026-11-21)
"อยากเห็นหน้าเว็บเลย นายทำทุกอย่างให้เลยได้ไหม" - user wants a web page on top of the room-booking API and asked the orchestrator to do everything.

## Scope (orchestrator defaults, accepted under "ทำทุกอย่างให้เลย")
- Small static web UI (HTML/CSS/vanilla JS, no build step, no new Go dependency) embedded in the binary via go:embed, served at GET / (and /static/*). Same origin as /api/v1, so no CORS.
- Screens: room list + create room; pick room + date -> day bookings timeline/list; create booking form; cancel booking (asks booker name); show RFC 9457 errors (409/422/403/503) in Thai-friendly messages. UI text in Thai.
- No auth (same as API).

## Conventions
Follow docs/ai/room-booking/00-brief.md Conventions (go-clean-arch). The UI is a delivery adapter: internal/adapter/web/ (embed + Register), wired in cmd/api/main.go.

## Decisions log
- 2026-11-21 - Treated as small request (orchestrate small-path): no req-analyst/architect; Gate 1/2 skipped because user said "ทำทุกอย่างให้เลย", <=3 tasks, no schema change, no new dependency. go-reviewer gate still runs - orchestrator
