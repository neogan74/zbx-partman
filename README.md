# zbx-partman

Manage partitions for `history*` and `trends*` tables in Zabbix on MySQL 8.x.

## What it does

- Creates **daily** partitions for `history`, `history_uint`, `history_str`, `history_log`, `history_text` N days ahead.
- Creates **monthly** partitions for `trends`, `trends_uint` M months ahead.
- Drops partitions older than the retention period via `ALTER TABLE ... DROP PARTITION` (instant operation, unlike `DELETE` used by Housekeeper).
- Idempotent — safe to run multiple times.
- Has a `dry-run` mode to preview the plan before applying.
- Protected against accidental mass cleanup: `min_partitions_to_keep` and `max_drops_per_run`.

## Why daily/monthly?

With 30 GB of data per day on `history_uint`, a monthly partition grows to ~900 GB — that means:
- very slow backups and restores,
- high load during `DROP PARTITION`,
- large unavailability window during table rebuild.

Daily partitions produce ~30 GB files that are dropped in seconds.

For `trends` (hourly aggregates) the data volume is an order of magnitude smaller, so monthly partitions are sufficient.

## Requirements

- MySQL 8.x with `innodb_file_per_table = ON`
- A DB user with `SELECT`, `ALTER` privileges on the `zabbix` schema and `SELECT` on `information_schema`
- Go 1.22+ to build (`go build ./cmd/zbx-partman`)

## ⚠️ Important: Zabbix settings before use

Once partitioning is in place, **disable Housekeeper** for history and trends:

> **Administration → General → Housekeeping**
>
> - Uncheck "Enable internal housekeeping" in the **History** and **Trends** sections.

Otherwise Housekeeper will concurrently try to delete data via `DELETE`, competing with DROP PARTITION and consuming DB resources.

## Build

```bash
go build -o zbx-partman ./cmd/zbx-partman
```

## Configuration

Copy `config.example.yaml` to `/etc/zbx-partman/config.yaml` and edit the DB connection and retention periods.

Create a DB user with the minimum required privileges:

```sql
CREATE USER 'zbx_partman'@'localhost' IDENTIFIED BY 'STRONG_PASSWORD';
GRANT SELECT, ALTER, DROP ON zabbix.* TO 'zbx_partman'@'localhost';
GRANT SELECT ON information_schema.* TO 'zbx_partman'@'localhost';
FLUSH PRIVILEGES;
```

## Usage

### 1. Inspect current state

```
zbx-partman -config /etc/zbx-partman/config.yaml inspect
```

Shows a table: which tables are partitioned, how many partitions each has, the oldest and newest partition names, and total size.

### 2. Initial conversion (if the table is not yet partitioned)

> **WARNING.** For tables >100 GB, `ALTER TABLE ... PARTITION BY` can run for hours and requires ~2x free disk space. For large tables **use `pt-online-schema-change`** from Percona Toolkit — see the section below.
>
> Take a backup before running.

First, do a dry-run:

```
zbx-partman -dry-run init history_uint
```

The tool will print the SQL it intends to execute. Review it. If everything looks good:

```
zbx-partman init history_uint
```

Repeat for each table you need.

### 3. Regular maintenance

Dry-run to preview the plan:

```
zbx-partman plan
```

Apply:

```
zbx-partman apply
```

### 4. Cron

```cron
# /etc/cron.d/zbx-partman
# Every day at 03:30 — maintain history/trends partitions
30 3 * * *  zbx-partman  /usr/local/bin/zbx-partman -config /etc/zbx-partman/config.yaml apply >> /var/log/zbx-partman.log 2>&1
```

### 5. systemd timer (alternative to cron)

`/etc/systemd/system/zbx-partman.service`:

```ini
[Unit]
Description=Zabbix partition maintenance
After=mysql.service

[Service]
Type=oneshot
User=zbx_partman
ExecStart=/usr/local/bin/zbx-partman -config /etc/zbx-partman/config.yaml apply
```

`/etc/systemd/system/zbx-partman.timer`:

```ini
[Unit]
Description=Run zbx-partman daily

[Timer]
OnCalendar=*-*-* 03:30:00
Persistent=true

[Install]
WantedBy=timers.target
```

```bash
systemctl enable --now zbx-partman.timer
```

## Initial migration of a large table via pt-online-schema-change

For tables in the hundreds of GB, a direct `ALTER TABLE` will lock the table for hours and require a lot of disk space. Use this approach instead:

```bash
pt-online-schema-change \
  --alter "PARTITION BY RANGE (clock) ( \
    PARTITION p20260506 VALUES LESS THAN (UNIX_TIMESTAMP('2026-05-07 00:00:00')), \
    PARTITION p20260507 VALUES LESS THAN (UNIX_TIMESTAMP('2026-05-08 00:00:00')), \
    ... \
    PARTITION p20260527 VALUES LESS THAN (UNIX_TIMESTAMP('2026-05-28 00:00:00')) \
  )" \
  D=zabbix,t=history_uint \
  --execute
```

The `ALTER` body can be generated with `zbx-partman -dry-run init history_uint` — it will print the required SQL.

Once the table is partitioned, `zbx-partman apply` will maintain it normally.

## Metrics (optional)

If `metrics.enabled: true` is set, an `/metrics` endpoint for Prometheus is exposed with:

- `zbx_partman_partitions_created_total{table=...}`
- `zbx_partman_partitions_dropped_total{table=...}`
- `zbx_partman_errors_total{phase=...}`
- `zbx_partman_run_duration_seconds`
- `zbx_partman_last_success_unix`

For cron-based runs (short-lived processes) metrics are usually not needed — parsing logs is easier. Enable them if you run zbx-partman as a daemon.

## Logs

The tool writes structured JSON logs to stdout (slog). Each entry contains `table`, `count`, `freed_bytes`, etc. — convenient for aggregation.

For plain-text output use `logging.format: text` in the config.

## Tests

```
go test ./...
```

## Project structure

```
cmd/zbx-partman/        # CLI
internal/config/        # YAML loading
internal/db/            # MySQL connection + information_schema queries
internal/partition/     # naming, plan, manager, init
internal/logger/        # slog wrapper
internal/metrics/       # Prometheus
```

## Safety

- DROP PARTITION is never applied to a partition within the retention window. Double-checked: partition name + its `LessThan` against the computed cutoff.
- MAXVALUE partitions (if created manually by an operator) are **never** dropped automatically.
- `min_partitions_to_keep` — guarantees that at least N partitions remain after any drop.
- `max_drops_per_run` — at most N drops per run. If there are more candidates, the oldest ones are processed first and the rest are handled in the next run.

## What it does NOT do

- Does not manage `events`, `auditlog`, `acknowledges` — those have their own structure and Housekeeper handles them fine.
- Does not take backups or export data before deletion. DROP PARTITION is permanent.
- Does not manage Zabbix configuration (Housekeeper toggle) — that must be done manually.
