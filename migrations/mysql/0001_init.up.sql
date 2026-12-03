-- MySQL 8.0.16+ (CHECK enforced) / MariaDB 10.6+
-- MariaDB: change the table COLLATE below to utf8mb4_unicode_ci (utf8mb4_0900_ai_ci does not exist there).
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
