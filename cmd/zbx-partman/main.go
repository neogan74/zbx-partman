// Command zbx-partman управляет партициями таблиц history*/trends* в Zabbix MySQL.
package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"sort"
	"syscall"
	"text/tabwriter"
	"time"

	"log/slog"

	"github.com/neogan74/zbx-partman/internal/config"
	"github.com/neogan74/zbx-partman/internal/db"
	"github.com/neogan74/zbx-partman/internal/logger"
	"github.com/neogan74/zbx-partman/internal/metrics"
	"github.com/neogan74/zbx-partman/internal/partition"
)

const usage = `zbx-partman — управление партициями Zabbix history*/trends*

Использование:
  zbx-partman [-config PATH] [-dry-run] <command> [args]

Команды:
  inspect          показать текущее состояние партиций
  plan             показать что будет сделано (без изменений в БД)
  apply            применить план (создать/удалить партиции)
  init <table>     первичная конвертация существующей таблицы (ОПАСНО, читайте README)

Флаги:
  -config PATH     путь к YAML-конфигу (по умолчанию /etc/zbx-partman/config.yaml)
  -dry-run         для apply/init — только показать SQL, не выполнять
  -version         показать версию
`

var version = "dev"

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run() error {
	cfgPath := flag.String("config", "/etc/zbx-partman/config.yaml", "path to config file")
	dryRun := flag.Bool("dry-run", false, "do not execute, only print SQL")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	flag.Parse()

	if *showVersion {
		fmt.Println(version)
		return nil
	}

	args := flag.Args()
	if len(args) == 0 {
		flag.Usage()
		return errors.New("command required")
	}

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	if *dryRun {
		cfg.Safety.DryRun = true
	}

	log := logger.New(cfg.Logging.Level, cfg.Logging.Format)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	pool, err := db.Open(ctx, cfg.Database.DSN, cfg.Database.ConnectTimeout)
	if err != nil {
		return fmt.Errorf("connect db: %w", err)
	}
	defer pool.Close()

	schema, err := db.CurrentSchema(ctx, pool)
	if err != nil {
		return err
	}
	log.Debug("connected", "schema", schema)

	if cfg.Metrics.Enabled {
		go func() {
			if err := metrics.Serve(ctx, cfg.Metrics.Listen, log); err != nil {
				log.Error("metrics server", "err", err)
			}
		}()
	}

	cmd := args[0]
	switch cmd {
	case "inspect":
		return cmdInspect(ctx, cfg, pool, schema)
	case "plan":
		return cmdPlan(ctx, cfg, pool, schema, log, true)
	case "apply":
		return cmdPlan(ctx, cfg, pool, schema, log, false)
	case "init":
		if len(args) < 2 {
			return errors.New("init requires <table> argument")
		}
		return cmdInit(ctx, cfg, pool, schema, log, args[1])
	default:
		flag.Usage()
		return fmt.Errorf("unknown command: %s", cmd)
	}
}

// tableWithGroup пара "имя таблицы → её группа".
type tableWithGroup struct {
	Name  string
	Group config.TableGroup
}

func allTables(cfg *config.Config) []tableWithGroup {
	var out []tableWithGroup
	groupNames := make([]string, 0, len(cfg.Tables))
	for k := range cfg.Tables {
		groupNames = append(groupNames, k)
	}
	sort.Strings(groupNames)
	for _, gn := range groupNames {
		g := cfg.Tables[gn]
		for _, t := range g.Names {
			out = append(out, tableWithGroup{Name: t, Group: g})
		}
	}
	return out
}

func cmdInspect(ctx context.Context, cfg *config.Config, pool *sql.DB, schema string) error {
	tables := allTables(cfg)
	names := make([]string, len(tables))
	for i, t := range tables {
		names[i] = t.Name
	}

	insp := db.NewInspector(pool, schema)
	states, err := insp.Inspect(ctx, names)
	if err != nil {
		return err
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "TABLE\tPARTITIONED\tCOUNT\tOLDEST\tNEWEST\tTOTAL_SIZE")
	for _, st := range states {
		if !st.IsPartitioned {
			fmt.Fprintf(w, "%s\tno\t-\t-\t-\t-\n", st.Name)
			continue
		}
		var total int64
		var oldest, newest string
		if len(st.Partitions) > 0 {
			oldest = st.Partitions[0].Name
			newest = st.Partitions[len(st.Partitions)-1].Name
		}
		for _, p := range st.Partitions {
			total += p.SizeBytes
		}
		fmt.Fprintf(w, "%s\tyes\t%d\t%s\t%s\t%s\n",
			st.Name, len(st.Partitions), oldest, newest, humanBytes(total))
	}
	return w.Flush()
}

// cmdPlan покрывает и plan и apply (planOnly=true для plan).
func cmdPlan(ctx context.Context, cfg *config.Config, pool *sql.DB, schema string,
	log *slog.Logger, planOnly bool,
) error {
	tables := allTables(cfg)
	names := make([]string, len(tables))
	for i, t := range tables {
		names[i] = t.Name
	}

	insp := db.NewInspector(pool, schema)
	states, err := insp.Inspect(ctx, names)
	if err != nil {
		return err
	}

	groupByTable := make(map[string]config.TableGroup, len(tables))
	for _, t := range tables {
		groupByTable[t.Name] = t.Group
	}

	now := time.Now().UTC()
	mgr := partition.NewManager(pool, schema, log, cfg.Database.QueryTimeout)

	start := time.Now()
	defer func() {
		phase := "apply"
		if planOnly {
			phase = "plan"
		}
		metrics.RunDuration.WithLabelValues(phase).Observe(time.Since(start).Seconds())
	}()

	var planErrors int
	for _, st := range states {
		grp := groupByTable[st.Name]
		plan, err := partition.Build(st, grp, cfg.Safety, now)
		if err != nil {
			log.Error("build plan failed", "table", st.Name, "err", err)
			planErrors++
			continue
		}

		// dryRun = planOnly OR cfg.Safety.DryRun
		dry := planOnly || cfg.Safety.DryRun
		if err := mgr.Apply(ctx, plan, dry); err != nil {
			log.Error("apply failed", "table", st.Name, "err", err)
			planErrors++
			continue
		}
	}

	if planErrors > 0 {
		return fmt.Errorf("%d table(s) failed", planErrors)
	}
	if !planOnly && !cfg.Safety.DryRun {
		metrics.LastSuccessUnix.SetToCurrentTime()
	}
	log.Info("done", "tables", len(states), "duration_ms", time.Since(start).Milliseconds())
	return nil
}

func cmdInit(ctx context.Context, cfg *config.Config, pool *sql.DB, schema string,
	log *slog.Logger, table string,
) error {
	// Найдём группу для этой таблицы.
	var grp config.TableGroup
	var found bool
	for _, t := range allTables(cfg) {
		if t.Name == table {
			grp = t.Group
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("table %q not found in config", table)
	}

	stmt, err := partition.Init(ctx, pool, schema, table, grp, log, cfg.Database.QueryTimeout, cfg.Safety.DryRun)
	if err != nil {
		return err
	}
	if cfg.Safety.DryRun {
		fmt.Println("-- dry-run; would execute:")
		fmt.Println(stmt)
	}
	return nil
}

func humanBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(b)/float64(div), "KMGTPE"[exp])
}
