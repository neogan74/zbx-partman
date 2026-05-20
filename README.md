# zbx-partman

Управление партициями таблиц `history*` и `trends*` в Zabbix на MySQL 8.x.

## Что делает

- Создаёт **дневные** партиции для `history`, `history_uint`, `history_str`, `history_log`, `history_text` на N дней вперёд.
- Создаёт **месячные** партиции для `trends`, `trends_uint` на M месяцев вперёд.
- Удаляет партиции старше retention периода через `ALTER TABLE ... DROP PARTITION` (мгновенная операция, в отличие от `DELETE` Housekeeper'а).
- Идемпотентен — безопасен при повторных запусках.
- Имеет `dry-run` режим для проверки плана перед применением.
- Защищён от случайной массовой чистки: `min_partitions_to_keep` и `max_drops_per_run`.

## Почему дневные/месячные?

При 30GB данных в день на `history_uint` месячная партиция получается ~900GB — это:
- очень долгий бэкап и восстановление,
- нагрузка при `DROP PARTITION`,
- большой объём недоступности при пересборке таблицы.

Дневные партиции дают файлы по ~30GB которые удаляются за секунды.

Для `trends` (агрегаты по часу) данных на порядок меньше, поэтому месячных хватает.

## Требования

- MySQL 8.x с `innodb_file_per_table = ON`
- Пользователь БД с правами `SELECT`, `ALTER` на схему `zabbix` и `SELECT` на `information_schema`
- Go 1.22+ для сборки (`go build ./cmd/zbx-partman`)

## ⚠️ Важно: настройки Zabbix перед использованием

После того как партиционирование заработало, **отключите Housekeeper** для history и trends:

> **Administration → General → Housekeeping**
>
> - Снимите галочки "Enable internal housekeeping" в секциях **History** и **Trends**.

Иначе Housekeeper будет параллельно пытаться удалять данные через `DELETE`, конкурируя с DROP PARTITION и съедая ресурсы БД.

## Сборка

```bash
go build -o zbx-partman ./cmd/zbx-partman
```

## Конфигурация

Скопируйте `config.example.yaml` в `/etc/zbx-partman/config.yaml` и отредактируйте подключение к БД и retention периоды.

Создайте пользователя БД с минимально необходимыми правами:

```sql
CREATE USER 'zbx_partman'@'localhost' IDENTIFIED BY 'STRONG_PASSWORD';
GRANT SELECT, ALTER, DROP ON zabbix.* TO 'zbx_partman'@'localhost';
GRANT SELECT ON information_schema.* TO 'zbx_partman'@'localhost';
FLUSH PRIVILEGES;
```

## Использование

### 1. Посмотреть текущее состояние

```
zbx-partman -config /etc/zbx-partman/config.yaml inspect
```

Покажет таблицу: какие из таблиц партиционированы, сколько в них партиций, имена самой старой и новой, суммарный размер.

### 2. Первичная конвертация (если таблица ещё не партиционирована)

> **ВНИМАНИЕ.** Для таблиц >100GB операция `ALTER TABLE ... PARTITION BY` идёт часами и требует ~2x свободного места на диске. На больших таблицах **используйте `pt-online-schema-change`** из Percona Toolkit, см. секцию ниже.
>
> Сделайте бэкап перед запуском.

Сначала dry-run:

```
zbx-partman -dry-run init history_uint
```

Скрипт выведет SQL, который собирается выполнить. Проверьте его. Если всё ок:

```
zbx-partman init history_uint
```

Повторите для каждой нужной таблицы.

### 3. Регулярное обслуживание

Dry-run чтобы посмотреть план:

```
zbx-partman plan
```

Применить:

```
zbx-partman apply
```

### 4. Cron

```cron
# /etc/cron.d/zbx-partman
# Каждый день в 03:30 — поддерживать партиции history/trends
30 3 * * *  zbx-partman  /usr/local/bin/zbx-partman -config /etc/zbx-partman/config.yaml apply >> /var/log/zbx-partman.log 2>&1
```

### 5. systemd timer (альтернатива cron)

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

## Первичная миграция большой таблицы через pt-online-schema-change

Для таблиц в сотни GB прямой `ALTER TABLE` заблокирует таблицу на часы и потребует много места. Лучше так:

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

Тело `ALTER` можно сгенерировать через `zbx-partman -dry-run init history_uint` — он выведет нужный SQL.

После того как таблица станет партиционированной, `zbx-partman apply` будет нормально её обслуживать.

## Метрики (опционально)

Если включить `metrics.enabled: true`, поднимется endpoint `/metrics` для Prometheus с:

- `zbx_partman_partitions_created_total{table=...}`
- `zbx_partman_partitions_dropped_total{table=...}`
- `zbx_partman_errors_total{phase=...}`
- `zbx_partman_run_duration_seconds`
- `zbx_partman_last_success_unix`

Для cron-запусков (короткие процессы) метрики обычно не нужны — лучше парсить логи. Включайте если запускаете как демон.

## Логи

Скрипт пишет в stdout структурированные JSON-логи (slog). Каждая запись содержит `table`, `count`, `freed_bytes` и т.п. — удобно для агрегации.

Для текстового вывода используйте `logging.format: text` в конфиге.

## Тесты

```
go test ./...
```

## Структура проекта

```
cmd/zbx-partman/        # CLI
internal/config/        # загрузка YAML
internal/db/            # подключение к MySQL + чтение information_schema
internal/partition/     # naming, plan, manager, init
internal/logger/        # slog wrapper
internal/metrics/       # Prometheus
```

## Безопасность

- DROP PARTITION никогда не применяется к партиции в окне retention. Двойная проверка: имя партиции + её `LessThan` против вычисленного cutoff.
- MAXVALUE-партиции (если оператор создаст вручную) **никогда** не удаляются автоматически.
- `min_partitions_to_keep` — гарантия что после удаления останется минимум N партиций.
- `max_drops_per_run` — за один запуск максимум N удалений. Если кандидатов больше — обрабатываются самые старые, остальные на следующий день.

## Что НЕ делает

- Не управляет `events`, `auditlog`, `acknowledges` — у них своя структура и Housekeeper для них работает нормально.
- Не делает бэкапов, не выгружает данные перед удалением. DROP PARTITION = безвозвратно.
- Не управляет конфигурацией самого Zabbix (Housekeeper toggle) — это нужно сделать руками.
