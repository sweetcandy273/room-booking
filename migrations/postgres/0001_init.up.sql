-- PostgreSQL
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

-- Supports: overlap check (room_id = ? AND status = 'active' AND start_at range AND end_at > ?),
-- the day list, and the room_id foreign key.
CREATE INDEX idx_bookings_room_status_start ON bookings (room_id, status, start_at, end_at);
