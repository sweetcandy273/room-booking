# Requirements: room-booking

## Goal
A REST API for managing meeting rooms and booking them by time range. It guarantees that two active bookings never overlap in the same room, even under concurrent requests, on both PostgreSQL and MySQL/MariaDB. There is no login yet; the booker name is sent in the request.

## Actors
- Booker: any API client that creates, views and cancels bookings, identified only by `booker_name` in the request (no authentication).
- Room admin: any API client that creates rooms (no role separation yet; same unauthenticated client).
- System: enforces the invariants (no overlap, duration limits, no past booking).

## Scope
In scope:
- Rooms: create, get by id, list (paginated). Fields: name, capacity (seats).
- Bookings: create for a room with start/end; list a room's bookings for a chosen date; cancel a booking.
- Overlap prevention enforced at DB/transaction level, portable across PostgreSQL and MySQL.
- Validation of duration (15 min to 4 h), start not in the past, field limits.
- Error responses per api-design (RFC 9457 problem details).

Out of scope:
- Authentication, authorization, roles, users table.
- Room update/delete, booking update/reschedule.
- Recurring bookings, multi-room booking, notifications, calendar export.
- Opening hours, holidays, room amenities/locations, booking approval workflow.
- Listing bookings across all rooms or by booker.

## User stories
- US-1 As a room admin, I want to create a room with a name and seat capacity, so that it can be booked.
- US-2 As a booker, I want to get a room by id, so that I can see its details.
- US-3 As a booker, I want to list rooms with pagination, so that I can choose a room.
- US-4 As a booker, I want to book a room for a start/end time under my name, so that I have it reserved.
- US-5 As a booker, I want to be refused when the slot overlaps an existing booking, even when someone else books at the same instant, so that there are no double bookings.
- US-6 As a booker, I want to list a room's bookings on a given date, so that I can see which times are free.
- US-7 As a booker, I want to cancel my booking, so that the slot is freed for others.

## Acceptance criteria

Common conventions (apply to all ACs): JSON bodies; errors are `application/problem+json` (RFC 9457) with `status`, `title`, `detail`; malformed JSON or wrong types -> 400; well-formed but rule-violating input -> 422; unknown resource -> 404; state conflict -> 409. Indicative endpoints (final contract is the architect's): `POST /api/v1/rooms`, `GET /api/v1/rooms/{id}`, `GET /api/v1/rooms`, `POST /api/v1/rooms/{id}/bookings`, `GET /api/v1/rooms/{id}/bookings?date=`, `POST /api/v1/bookings/{id}/cancel`.

### US-1 Create room
- AC-1.1 Given valid `{"name":"Alpha","capacity":10}`, When POST rooms, Then 201, body has `id`, `name:"Alpha"`, `capacity:10`, `created_at`, and a `Location` header for the new room.
- AC-1.2 Given `name` with leading/trailing spaces `"  Alpha  "`, When created, Then the stored/returned name is trimmed `"Alpha"`.
- AC-1.3 Given an empty or whitespace-only name, or a name longer than 100 characters (runes), When created, Then 422 with the field error on `name`. A 100-character name is accepted.
- AC-1.4 Given capacity < 1 or > 1000 (e.g. 0, -5, 1001), When created, Then 422 with field error on `capacity`. Capacity 1 and 1000 are accepted.
- AC-1.5 Given capacity missing or sent as a non-integer (`"ten"`, `10.5`), When created, Then 400 or 422 (malformed type -> 400; missing -> 422).
- AC-1.6 Given a room named "Alpha" exists, When creating "alpha" or " ALPHA " (case-insensitive, trimmed), Then 409 conflict and no new room is stored.
- AC-1.7 Given two concurrent creates with the same name, When both run, Then exactly one gets 201 and the other 409 (DB unique constraint).
- AC-1.8 Given invalid JSON body, When created, Then 400.

### US-2 Get room
- AC-2.1 Given an existing room id, When GET, Then 200 with the room fields.
- AC-2.2 Given a non-existent id, When GET, Then 404 problem response.
- AC-2.3 Given a non-numeric/invalid id format, When GET, Then 400 (or 404 if id is UUID-typed and unparsable is treated as not found; architect to pick one and apply consistently).

### US-3 List rooms
- AC-3.1 Given 25 rooms and no params, When GET rooms, Then 200 with 20 items (default `page_size=20`), plus pagination metadata (`page`, `page_size`, `total`), ordered by name ascending (ties by id).
- AC-3.2 Given `page=2&page_size=20` with 25 rooms, When GET, Then 5 items; `page=3` returns an empty list with 200 (not 404).
- AC-3.3 Given `page_size=101`, `page_size=0`, `page=0` or non-numeric values, When GET, Then 422 (max page_size 100, min page 1).
- AC-3.4 Given no rooms, When GET, Then 200 with an empty array `[]` (not null) and `total:0`.

### US-4 Create booking
Request: `{"booker_name":"Somchai","start_time":"2026-12-01T09:00:00+07:00","end_time":"2026-12-01T10:00:00+07:00"}`.
- AC-4.1 Given an existing room and valid future range of 60 min with no conflict, When POST, Then 201 with `id`, `room_id`, `booker_name`, `start_time`, `end_time` (RFC 3339), `status:"active"`, `created_at`.
- AC-4.2 Given non-existent room id, When POST, Then 404.
- AC-4.3 Given `start_time`/`end_time` without a UTC offset (e.g. `2026-12-01T09:00:00`) or not RFC 3339, When POST, Then 422 with field error (400 if not even a string).
- AC-4.4 Given `end_time <= start_time`, When POST, Then 422.
- AC-4.5 Given duration 14 min 59 s (or any < 15 min), When POST, Then 422. Duration exactly 15 min is accepted.
- AC-4.6 Given duration 4 h 00 min 01 s (or any > 4 h), When POST, Then 422. Duration exactly 4 h is accepted.
- AC-4.7 Given `start_time` earlier than server `now` (UTC instant comparison, regardless of offset used), When POST, Then 422. A `start_time` equal to or later than `now` at validation time is accepted.
- AC-4.8 Given `start_time` or `end_time` with non-zero seconds or sub-seconds, When POST, Then 422 (times must be minute-precision). Times need not be on 15-minute boundaries (e.g. 09:07 to 09:22 is valid).
- AC-4.9 Given `booker_name` empty/whitespace or > 100 characters, When POST, Then 422; name is trimmed before storing.
- AC-4.10 Given the same instant expressed with different offsets (`+07:00` vs `Z`), When stored and returned, Then they represent the same instant; storage is UTC, response times are RFC 3339 in UTC (`Z`).

### US-5 No overlap
Overlap is defined on half-open intervals [start, end): existing A and new B overlap iff `A.start < B.end AND B.start < A.end`. Only bookings with status `active` count.
- AC-5.1 Given an active booking 09:00-10:00 in room R, When booking R for 09:30-10:30, Then 409 conflict.
- AC-5.2 Given the same booking, When booking R for 08:30-09:30, 09:15-09:45 (inside), 08:00-11:00 (enclosing), or exactly 09:00-10:00 (identical), Then each returns 409.
- AC-5.3 Given the same booking, When booking R for 10:00-11:00 (starts at existing end) or 08:00-09:00 (ends at existing start), Then each returns 201 (back-to-back allowed).
- AC-5.4 Given an active booking in room R 09:00-10:00, When booking a different room R2 for 09:00-10:00, Then 201 (rooms are independent).
- AC-5.5 Given N >= 20 concurrent requests (separate connections/goroutines) booking the same room with overlapping ranges (including identical ones), When all complete, Then exactly one gets 201, all others 409, and the DB contains exactly one active booking for that range; no 5xx, no deadlock error surfaced to the client.
- AC-5.6 Given concurrent requests for non-overlapping ranges in the same room (e.g. N back-to-back slots), When all complete, Then all get 201.
- AC-5.7 The overlap guarantee holds on both PostgreSQL and MySQL/MariaDB (the same concurrency test passes against both), and does not rely on application-level locks or in-memory state (must work with multiple API replicas).
- AC-5.8 Given a cancelled booking 09:00-10:00 in room R, When booking R for 09:00-10:00, Then 201 (cancelled bookings free the slot).
- AC-5.9 The 409 problem response identifies the cause as a booking conflict (distinct `type`/`title` from the room-name conflict) and does not leak other bookers' names.

### US-6 List bookings of a room on a date
- AC-6.1 Given bookings for room R on 2026-12-01 and `GET rooms/R/bookings?date=2026-12-01`, When requested, Then 200 with all bookings of R that overlap that calendar day [00:00, 24:00) in the request timezone, ordered by `start_time` ascending.
- AC-6.2 Given a booking 23:30 on 12-01 to 00:30 on 12-02 (in the request timezone), When listing 12-01 and 12-02, Then it appears in both.
- AC-6.3 Given a booking ending exactly 00:00 of the requested date, or starting exactly at 00:00 of the next day, When listing that date, Then it is not included (half-open day).
- AC-6.4 Given cancelled bookings on that date, When listing, Then they are excluded by default and included with `include_cancelled=true`, showing `status:"cancelled"`.
- AC-6.5 Given bookings in other rooms, When listing room R, Then only R's bookings are returned.
- AC-6.6 Given `date` missing or not `YYYY-MM-DD` (e.g. `2026-13-01`, `01/12/2026`), When requested, Then 422.
- AC-6.7 Given an optional `tz` query param with an IANA name (e.g. `tz=Asia/Bangkok`), When requested, Then the day boundaries use that zone; with an invalid name (e.g. `tz=Foo/Bar`) -> 422; when omitted, the service default zone applies (see Assumptions/OQ-1). Day boundaries are computed correctly in the zone (a booking at 2026-12-01T17:30Z is on 12-02 in Asia/Bangkok).
- AC-6.8 Given a non-existent room id, When listing, Then 404. Given an existing room with no bookings that day, Then 200 with `[]`.
- AC-6.9 Past dates are allowed (200).

### US-7 Cancel booking
Request: `POST /bookings/{id}/cancel` with `{"booker_name":"Somchai"}`.
- AC-7.1 Given an active booking that has not ended and `booker_name` matching the booking's (trimmed, case-insensitive), When cancelled, Then 200 with `status:"cancelled"` and `cancelled_at` set; the record is kept (soft cancel, not deleted).
- AC-7.2 Given the booking was cancelled, When another booker books an overlapping slot, Then it succeeds (see AC-5.8).
- AC-7.3 Given non-existent booking id, When cancelled, Then 404.
- AC-7.4 Given `booker_name` that does not match, When cancelled, Then 403 and the booking remains active. Missing/empty `booker_name` -> 422.
- AC-7.5 Given an already cancelled booking (and matching name), When cancelled again, Then 200 and unchanged (idempotent; `cancelled_at` not overwritten).
- AC-7.6 Given a booking whose `end_time` is in the past, When cancelled, Then 409 (past bookings are history and cannot be cancelled). A booking in progress (start <= now < end) can be cancelled.
- AC-7.7 Given concurrent cancel and re-book of the same slot, When both run, Then the result is consistent: either the re-book gets 409 (cancel not yet committed) or 201 (after), never two active overlapping bookings.

## Non-functional
- Concurrency/integrity: overlap prevention is enforced in the database layer (transaction plus locking, or constraint where supported) with behavior verified on PostgreSQL and MySQL; PostgreSQL-only features (e.g. exclusion constraints) may be used only if an equivalent MySQL strategy exists, such as locking the room row with `SELECT ... FOR UPDATE` inside the booking transaction and then checking overlap.
- Time: all instants stored in UTC; API accepts and emits RFC 3339; "now" comes from an injectable clock for testing.
- Performance: create booking p95 < 100 ms and list/get p95 < 50 ms at 50 rps on a single instance with up to 100k bookings; the bookings-by-room-and-time query is index-backed (index on room_id, start_time, end_time); no N+1 (per resource-budget.yaml).
- Security: input length limits, parameterized queries only (GORM), request body size limit (e.g. 64 KB), no stack traces or SQL in error responses. Without auth, the cancel name check is a convenience control, not security; this is documented.
- Data retention: bookings and cancelled bookings are kept indefinitely (no purge in this scope); no personal data beyond `booker_name`.
- Observability: structured logs with request id; log booking conflict outcomes at info level; health endpoint (`/healthz`); error rate and latency metrics are desirable.
- Portability: migrations are provided as versioned SQL for both postgres and mysql; repository tests run on sqlite (unit) plus PostgreSQL and MySQL (integration, concurrency).

## Data
- Room: id, name (1-100, unique case-insensitively after trim), capacity (int, 1-1000), created_at.
- Booking: id, room_id (FK Room), booker_name (1-100), start_time (UTC), end_time (UTC), status (`active` | `cancelled`), cancelled_at (nullable), created_at.
- Derived rules: duration = end - start in [15 min, 4 h]; overlap on [start, end) among `active` bookings of the same room.

## Assumptions
- A-1 Timestamps are RFC 3339 with explicit offset and stored in UTC; responses use UTC (`Z`).
- A-2 Default service timezone for the `date` query when `tz` is omitted is `Asia/Bangkok` (configurable via env, e.g. `DEFAULT_TZ`); see OQ-1.
- A-3 No 15-minute slot alignment is required; times must have zero seconds. Duration need not be a multiple of 15 min; only the 15 min to 4 h bounds apply.
- A-4 "Not in the past" means `start_time >= now` (instant comparison, no grace window). No maximum advance-booking horizon.
- A-5 Room name is unique case-insensitively after trimming; names 1-100 chars; capacity 1-1000; room list default page_size 20, max 100, sorted by name.
- A-6 Cancellation is a soft cancel (status `cancelled`), freeing the slot; idempotent; requires matching `booker_name` (case-insensitive, trimmed) as a light guard; see OQ-2.
- A-7 Bookings that have already ended cannot be cancelled (409); in-progress bookings can; see OQ-3.
- A-8 "Bookings on a date" means any booking overlapping the calendar day [00:00, 24:00) in the effective timezone; cancelled excluded unless `include_cancelled=true`.
- A-9 Status codes: 201 create, 200 get/list/cancel, 400 malformed, 403 cancel name mismatch, 404 not found, 409 conflict (overlap, duplicate room name, cancelling an ended booking), 422 validation. Errors use RFC 9457.
- A-10 Rooms cannot be updated or deleted in this iteration; `booker_name` is free text, not identity.
- A-11 The API is versioned under `/api/v1`.

## Open questions
- OQ-1 Which timezone should the `date` filter use when `tz` is not given? Recommended default: `Asia/Bangkok` (configurable by env, overridable by `tz` param) because users are in Thailand; UTC is the alternative.
- OQ-2 Should cancel require the booker name to match? Recommended default: yes, `booker_name` must match (case-insensitive) else 403; the alternative is anyone can cancel by id (simpler but unsafe).
- OQ-3 May a booking that is already in progress or finished be cancelled? Recommended default: in-progress can be cancelled (frees the remaining time); finished cannot (409).
