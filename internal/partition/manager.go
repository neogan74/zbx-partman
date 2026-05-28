package partition

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/neogan74/zbx-partman/internal/metrics"
)

// Manager executes ALTER TABLE statements to apply partition plans.
type Manager struct {
	pool         *sql.DB
	schema       string
	log          *slog.Logger
	queryTimeout time.Duration
}

func NewManager(pool *sql.DB, schema string, log *slog.Logger, queryTimeout time.Duration) *Manager {
	return &Manager{pool: pool, schema: schema, log: log, queryTimeout: queryTimeout}
}

// Apply applies the plan for a single table. When dryRun=true it only logs the SQL.
func (m *Manager) Apply(ctx context.Context, plan Plan, dryRun bool) error {
	tableLog := m.log.With("table", plan.Table)

	for _, w := range plan.Warnings {
		tableLog.Warn(w)
	}
	if !plan.IsPartitioned {
		// init is required as a separate command; skip in normal run.
		return nil
	}

	if len(plan.ToCreate) > 0 {
		sqlStmt := buildAddPartitionSQL(m.schema, plan.Table, plan.ToCreate)
		tableLog.Info("creating partitions",
			"count", len(plan.ToCreate),
			"first", plan.ToCreate[0].Name,
			"last", plan.ToCreate[len(plan.ToCreate)-1].Name,
		)
		tableLog.Debug("SQL", "stmt", sqlStmt)
		if dryRun {
			tableLog.Info("[dry-run] would execute ADD PARTITION")
		} else {
			if err := m.exec(ctx, sqlStmt); err != nil {
				metrics.Errors.WithLabelValues("create").Inc()
				return fmt.Errorf("ADD PARTITION on %s: %w", plan.Table, err)
			}
			metrics.PartitionsCreated.WithLabelValues(plan.Table).Add(float64(len(plan.ToCreate)))
		}
	}

	if len(plan.ToDrop) > 0 {
		names := make([]string, len(plan.ToDrop))
		var totalBytes int64
		for i, p := range plan.ToDrop {
			names[i] = p.Name
			totalBytes += p.SizeBytes
		}
		sqlStmt := buildDropPartitionSQL(m.schema, plan.Table, names)
		tableLog.Info("dropping partitions",
			"count", len(names),
			"first", names[0],
			"last", names[len(names)-1],
			"freed_bytes", totalBytes,
		)
		tableLog.Debug("SQL", "stmt", sqlStmt)
		if dryRun {
			tableLog.Info("[dry-run] would execute DROP PARTITION")
		} else {
			if err := m.exec(ctx, sqlStmt); err != nil {
				metrics.Errors.WithLabelValues("drop").Inc()
				return fmt.Errorf("DROP PARTITION on %s: %w", plan.Table, err)
			}
			metrics.PartitionsDropped.WithLabelValues(plan.Table).Add(float64(len(names)))
		}
	}

	if len(plan.ToCreate) == 0 && len(plan.ToDrop) == 0 {
		tableLog.Info("no changes needed")
	}
	return nil
}

func (m *Manager) exec(ctx context.Context, query string) error {
	qctx, cancel := context.WithTimeout(ctx, m.queryTimeout)
	defer cancel()
	_, err := m.pool.ExecContext(qctx, query)
	return err
}

// buildAddPartitionSQL builds ALTER TABLE ... ADD PARTITION (...).
// A single SQL statement for all new partitions at once — critical for performance
// (one metadata lock instead of N).
func buildAddPartitionSQL(schema, table string, specs []PartitionSpec) string {
	var sb strings.Builder
	sb.WriteString("ALTER TABLE `")
	sb.WriteString(schema)
	sb.WriteString("`.`")
	sb.WriteString(table)
	sb.WriteString("` ADD PARTITION (")
	for i, s := range specs {
		if i > 0 {
			sb.WriteString(", ")
		}
		fmt.Fprintf(&sb,
			"PARTITION `%s` VALUES LESS THAN (%d)",
			s.Name, s.LessThan.Unix())
	}
	sb.WriteString(")")
	return sb.String()
}

// buildDropPartitionSQL builds ALTER TABLE ... DROP PARTITION p1, p2, ...
func buildDropPartitionSQL(schema, table string, names []string) string {
	var sb strings.Builder
	sb.WriteString("ALTER TABLE `")
	sb.WriteString(schema)
	sb.WriteString("`.`")
	sb.WriteString(table)
	sb.WriteString("` DROP PARTITION ")
	for i, n := range names {
		if i > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString("`")
		sb.WriteString(n)
		sb.WriteString("`")
	}
	return sb.String()
}
