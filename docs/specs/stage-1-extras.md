# SPEC: Stage 1 extras: dedup, hypertable, batch writes, integration tests

Status: **Draft**, not implemented yet
Date: 2026-12-05
Builds on: Stage 1 (verified end to end, commit `b67aed3`)

## 1. Why

Stage 1 works but has four gaps an interviewer would find:

| # | Gap | Consequence today |
|---|-----|-------------------|
| G1 | No unique key on a reading | MQTT QoS 1 is *at-least-once*, so a redelivered message is stored twice |
| G2 | `readings` is a plain Postgres table | We run TimescaleDB but use none of it: no time partitioning, and no path to compression or retention |
| G3 | One `INSERT` per reading | One DB round trip per message, so throughput is capped by network latency, not by Postgres |
| G4 | Only parse/validate is tested | Migrations, SQL and the writer loop have never been run by a test, only by hand |

Goal: close all four, **with numbers** for G3 (resume bullet:
"batched inserts raised ingest throughput from X to Y rows/s").

## 2. Scope

In scope:
- Migration `002`: natural key `(device_id, ts)`, convert `readings` to a hypertable.
- `InsertReadings` (batch) with `ON CONFLICT DO NOTHING`, replacing `InsertReading`.
- Writer in ingest-svc flushes by **size or time**, whichever comes first.
- testcontainers integration tests for the store, behind a build tag.
- A benchmark: batch size 1 vs 100.
- `fake-car -dup` flag to demo dedup end to end.

Out of scope (later stages):
- Compression and retention policies on the hypertable (Stage 4, alongside dashboards).
- Retrying failed batches or a dead-letter queue (revisit once Stage 4 metrics show it matters).
- Prometheus metrics for drops and duplicates (Stage 4). This stage only logs.
- End-to-end test through MQTT (Stage 2 CI could add it).

## 3. Design

### 3.1 Schema: natural key + hypertable (G1, G2)

New file `internal/store/migrations/002_hypertable_natural_key.sql`:

```sql
CREATE EXTENSION IF NOT EXISTS timescaledb;

-- 1. Remove existing duplicates, or the new primary key can't be created.
DELETE FROM readings a
USING readings b
WHERE a.device_id = b.device_id
  AND a.ts = b.ts
  AND a.id > b.id;          -- keep the first-inserted copy

-- 2. Replace the surrogate key with the natural key.
ALTER TABLE readings DROP CONSTRAINT readings_pkey;
ALTER TABLE readings DROP COLUMN id;
ALTER TABLE readings ADD PRIMARY KEY (device_id, ts);

-- 3. The PK index (device_id, ts) already serves "latest for one device"
--    (btree scans backwards), so the old index is redundant.
DROP INDEX IF EXISTS idx_readings_device_ts;

-- 4. Partition by time. migrate_data moves existing rows into chunks.
SELECT create_hypertable('readings', by_range('ts'), migrate_data => true);
```

**Why the key changes and the hypertable belong in one migration:**
TimescaleDB requires that **every unique index on a hypertable include the
partitioning column** (`ts`). The current `id BIGSERIAL PRIMARY KEY` doesn't,
so `create_hypertable` would fail with *"cannot create a unique index without
the column ts"*. The natural key `(device_id, ts)` does include it. One change
fixes both G1 and G2.

**Decisions and trade-offs:**
- **Natural key instead of `id`.** Nothing reads `id`. The dedup key *is* the
  identity of a reading ("car-01 at 09:41:54.748"). Cost: the key is wider
  (TEXT + 8 bytes instead of 8 bytes) and there's no simple row id for future
  APIs. Stage 2 can page by `(device_id, ts)` instead.
- **Commit to TimescaleDB.** After `002` the schema no longer runs on plain
  Postgres. That's fine: compose and the integration tests both use the
  Timescale image, and Stage 4 needs Timescale's features.
- **Chunk interval: the default (7 days).** At hobby volume (a few rows/s),
  a 7-day chunk is a few MB. Tune it only when there's real data.
- **Microsecond collision.** Postgres `timestamptz` stores microseconds. Two
  *different* readings from one device in the same microsecond would merge.
  At ≤ 100 Hz per device this can't happen.

### 3.2 Store: `InsertReadings` (G1, G3)

```go
// InsertReadings writes rs in one statement and returns how many rows were
// actually inserted. len(rs) - inserted = duplicates skipped.
func (p *Postgres) InsertReadings(ctx context.Context, rs []telemetry.Reading) (inserted int64, err error)
```

SQL: a single multi-row insert built from arrays:

```sql
INSERT INTO readings (device_id, ts, gesture, speed, battery, rssi)
SELECT d, t, NULLIF(g, ''), s, b, r
FROM unnest($1::text[], $2::timestamptz[], $3::text[],
            $4::float8[], $5::float8[], $6::int[]) AS x(d, t, g, s, b, r)
ON CONFLICT (device_id, ts) DO NOTHING
```

**Why `unnest` and not the alternatives:**

| Option | Round trips | Works with `ON CONFLICT`? | Inserted count | Notes |
|---|---|---|---|---|
| Loop of `INSERT` (today) | N | ✅ | ✅ | Baseline: slow |
| `pgx.Batch` (pipelined) | 1 | ✅ | per row | N statements parsed server-side |
| `COPY FROM` | 1 | ❌ one duplicate fails the whole COPY | ❌ | Fastest, but needs a temp staging table + `INSERT … SELECT … ON CONFLICT` to dedup |
| **`INSERT … SELECT unnest(...)`** | **1** | **✅** | **✅ `RowsAffected()`** | One statement, atomic, simple |

`COPY` would be faster at very high volume. Note that as the upgrade path
(COPY into a temp table, then `INSERT … SELECT … ON CONFLICT`), but it isn't
worth the complexity at this scale.

Behaviour:
- `len(rs) == 0` → return `0, nil` without touching the DB.
- Duplicates *within* one batch are fine: `DO NOTHING` (unlike `DO UPDATE`)
  allows the same key twice in one statement.
- Empty `Gesture` → stored as `NULL` (same as today).
- `InsertReading` (single) is **removed**. One write path means less to test.

### 3.3 Writer: flush on size or time (G3)

Move the writer loop out of `main.go` into a new package so it can be
unit-tested without a DB:

```go
// internal/ingest/writer.go
type Sink interface {
    InsertReadings(ctx context.Context, rs []telemetry.Reading) (int64, error)
}

type Writer struct {
    Sink          Sink
    BatchSize     int           // flush when this many are buffered
    FlushInterval time.Duration // ...or when this much time has passed since the first buffered reading
    WriteTimeout  time.Duration // per flush
    Log           *slog.Logger
}

// Run reads from in until it is closed, then flushes what's left and returns.
func (w *Writer) Run(in <-chan telemetry.Reading)
```

Rules:
1. Append each reading to the current batch.
2. Flush when `len(batch) == BatchSize`, **or** when the timer fires
   (`FlushInterval` after the first reading of the batch).
3. When `in` is closed: flush the partial batch, then return. This keeps
   the graceful-shutdown guarantee "drain before exit".
4. Each flush uses a fresh `context.WithTimeout(context.Background(), WriteTimeout)`.
   This is the same reasoning as today: a write in progress must survive shutdown cancelling `ctx`.
5. On error: log `error` with `batch_size` and the error, **drop the batch**,
   and continue. (No retry this stage. See §2.)
6. Duplicates skipped (`len - inserted`) are logged at `debug`. They're
   expected under QoS 1, not a warning.

The timer starts at the *first* reading, not on a free-running ticker, so an
idle service doesn't wake up for nothing and the added latency is bounded by
`FlushInterval`.

New config (`internal/config`, env vars, documented in README):

| Var | Default | Why this default |
|---|---|---|
| `BATCH_SIZE` | `100` | Big enough to amortize the round trip, small enough that a failed batch loses little |
| `FLUSH_INTERVAL` | `200ms` | Bounds the extra latency a reading waits before it's visible in the DB |

`WRITE_TIMEOUT` (3s) now applies per batch.

**Trade-off to state in the README:** batching trades **latency** (≤ 200 ms
extra) and **blast radius** (a failed batch loses up to 100 readings instead
of 1) for **throughput**.

### 3.4 fake-car: `-dup` flag

`-dup 0.05` → 5% of messages are published **twice** with an identical
payload (same `ts`). This simulates a QoS 1 redelivery so dedup can be
demonstrated by hand (§5.3).

## 4. Tests

### 4.1 Unit: `internal/ingest/writer_test.go` (no Docker)

Uses a fake `Sink` that records each batch it receives.

| Case | Expect |
|---|---|
| Send exactly `BatchSize` readings | One flush of `BatchSize`, before the interval elapses |
| Send fewer than `BatchSize`, wait | One flush after ≈ `FlushInterval` |
| Send some, close the channel | Remaining readings flushed, `Run` returns |
| Close an empty channel | No flush, `Run` returns |
| Sink returns an error | Logged; the next batch is still attempted |

Timing tests use a short interval (e.g. 20ms) and an upper bound wait with
timeout, and run under `-race`.

### 4.2 Integration: `internal/store/postgres_integration_test.go`

- Build tag: `//go:build integration`. Plain `make test` stays fast and doesn't need Docker.
- New target: `make test-integration` → `go test -race -tags=integration ./...`
- testcontainers-go, image **`timescale/timescaledb:2.32.2-pg16`**. Pin it, and
  pin `docker-compose.yml` to the same tag, so tests and dev run the
  same DB (`latest-pg16` currently resolves to 2.32.2 / Postgres 16.16).
- One container per test package (`TestMain`), fresh schema per test.

| Case | Expect |
|---|---|
| `Migrate` on empty DB | `readings` listed in `timescaledb_information.hypertables`; PK is `(device_id, ts)` |
| `Migrate` twice | Second run is a no-op, no error |
| **Upgrade path:** apply only `001`, insert rows incl. a duplicate `(device_id, ts)`, then `Migrate` | Succeeds; duplicate removed; other rows preserved |
| `InsertReadings` with N distinct readings | returns N; N rows in table |
| Same reading in two separate calls | Second call returns 0; 1 row stored |
| Same reading twice in one batch | returns 1; 1 row stored |
| Empty gesture | stored as `NULL` |
| Empty slice | returns 0, nil |

### 4.3 Benchmark: numbers for the README

`BenchmarkInsertReadings` (integration tag), sub-benchmarks `batch=1`,
`batch=10`, `batch=100`, reporting **rows/s** via `b.ReportMetric`.
Record the results (and the machine they ran on) in the README's design-decisions
section.

## 5. Acceptance criteria

1. `make lint` and `make test` pass. `make test-integration` passes with Docker running.
2. All §4 cases exist and pass.
3. Manual end to end, on a fresh stack (`docker compose down -v && make up`):
   1. `go run ./cmd/fake-car -devices 3 -interval 100ms -dup 0.1` for ~10s
   2. `SELECT device_id, ts, count(*) FROM readings GROUP BY 1,2 HAVING count(*) > 1;` → **0 rows**
   3. `SELECT hypertable_name FROM timescaledb_information.hypertables;` → `readings`
   4. Stop ingest-svc → log shows the final flush, then `bye`, exit 0
4. Upgrading an existing Stage 1 database (one with data) works without `down -v`.
5. README updated: config table (`BATCH_SIZE`, `FLUSH_INTERVAL`), design decisions
   (natural key, hypertable, `unnest` vs `COPY`, batch trade-off, benchmark numbers),
   and the `make test-integration` command.
6. CLAUDE.md status updated.

## 6. Implementation order (each step is its own commit)

1. **Integration test harness** (testcontainers + `TestMain` + `make test-integration`),
   with tests for the *current* behaviour. This proves the harness before anything changes.
   Pin the Timescale image in compose too.
2. **Migration 002**: write the migration tests first (they fail), then the SQL.
3. **`InsertReadings`**: tests first, then the implementation. Remove `InsertReading`.
4. **`internal/ingest.Writer`** + unit tests, wire into `main.go`, add the config vars.
5. **Benchmark**, run it, record the numbers.
6. **`fake-car -dup`**, manual check (§5.3), README + CLAUDE.md.

## 7. Open questions (for Pattapon)

1. **Does the real ESP32 send `ts`?** Dedup relies on it. If a payload has no
   `ts`, `Parse` uses the *arrival* time, so a redelivered copy gets a
   different `ts` and is **not** deduped. If the car has no synced clock (no NTP),
   options: (a) have the car send a per-device sequence number `seq` and key on
   `(device_id, seq)`, or (b) accept the gap. Recommendation: add NTP sync on the
   ESP32 (`configTime()`) and send `ts`, so this design applies as is.
2. Are the batch defaults (100 / 200ms) fine for how you'll demo it? They can be
   tuned once the benchmark (step 5) gives real numbers.
