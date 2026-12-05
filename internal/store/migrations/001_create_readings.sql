CREATE TABLE IF NOT EXISTS readings (
    id         BIGSERIAL PRIMARY KEY,
    device_id  TEXT             NOT NULL,
    ts         TIMESTAMPTZ      NOT NULL,
    gesture    TEXT,
    speed      DOUBLE PRECISION NOT NULL,
    battery    DOUBLE PRECISION NOT NULL,
    rssi       INTEGER          NOT NULL,
    created_at TIMESTAMPTZ      NOT NULL DEFAULT now()
);

-- Most queries will be "latest readings for one device".
CREATE INDEX IF NOT EXISTS idx_readings_device_ts ON readings (device_id, ts DESC);
