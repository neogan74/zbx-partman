package partition

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/neogan74/zbx-partman/internal/config"
)

// Init конвертирует существующую (не партиционированную) таблицу в партиционированную.
//
// ВНИМАНИЕ: на больших таблицах (сотни GB) это операция на много часов
// и требует ~2x свободного места. Рекомендуется делать через
// pt-online-schema-change или хотя бы в окно обслуживания.
//
// Эта функция выполнит ALTER TABLE ... PARTITION BY RANGE (clock) (...),
// создав партиции от (now - retention) до (now + ahead).
// Старые данные с clock < первой партиции потеряются — поэтому
// первой создаём "охватную" партицию с LessThan = начало окна.
//
// Возвращает SQL который будет выполнен (для dry-run) или nil после успеха.
func Init(
	ctx context.Context,
	pool *sql.DB,
	schema, table string,
	group config.TableGroup,
	log *slog.Logger,
	queryTimeout time.Duration,
	dryRun bool,
) (string, error) {
	// Проверим что таблица существует и не партиционирована.
	var isPartitioned int
	err := pool.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM information_schema.PARTITIONS
		WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ? AND PARTITION_NAME IS NOT NULL
	`, schema, table).Scan(&isPartitioned)
	if err != nil {
		return "", fmt.Errorf("check partitioning state: %w", err)
	}
	if isPartitioned > 0 {
		return "", fmt.Errorf("table %s.%s is already partitioned", schema, table)
	}

	// Желаемый набор партиций.
	now := time.Now().UTC()
	var specs []PartitionSpec
	switch group.Granularity {
	case config.GranularityDaily:
		specs = DesiredDaily(now, group.RetentionDays, group.CreateAheadDays)
	case config.GranularityMonthly:
		specs = DesiredMonthly(now, group.RetentionMonths, group.CreateAheadMonths)
	default:
		return "", fmt.Errorf("unknown granularity %q", group.Granularity)
	}
	if len(specs) == 0 {
		return "", fmt.Errorf("no partitions to create — check retention config")
	}

	stmt := buildInitSQL(schema, table, specs)

	log.Warn("table init is a heavy operation",
		"table", table,
		"hint", "for tables >100GB consider pt-online-schema-change",
		"partitions_to_create", len(specs))

	if dryRun {
		log.Info("[dry-run] would execute init", "table", table)
		return stmt, nil
	}

	qctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	log.Info("executing init ALTER TABLE — this may take hours on large tables", "table", table)
	if _, err := pool.ExecContext(qctx, stmt); err != nil {
		return stmt, fmt.Errorf("init ALTER on %s.%s: %w", schema, table, err)
	}
	log.Info("init completed", "table", table)
	return stmt, nil
}

func buildInitSQL(schema, table string, specs []PartitionSpec) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "ALTER TABLE `%s`.`%s` PARTITION BY RANGE (clock) (\n", schema, table)
	for i, s := range specs {
		if i > 0 {
			sb.WriteString(",\n")
		}
		fmt.Fprintf(&sb, "  PARTITION `%s` VALUES LESS THAN (%d)", s.Name, s.LessThan.Unix())
	}
	sb.WriteString("\n)")
	return sb.String()
}
