-- DESTRUCTIVE: deletes all rooms and bookings. Rollback of the initial schema only; never run after go-live.
DROP TABLE IF EXISTS bookings;
DROP TABLE IF EXISTS rooms;
