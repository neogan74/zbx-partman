package db

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
)

// PartitionInfo описывает одну партицию таблицы.
type PartitionInfo struct {
	Name       string
	LessThan   int64 // граница из PARTITION_DESCRIPTION (UNIX timestamp)
	IsMaxValue bool  // true для MAXVALUE-партиции
	SizeBytes  int64 // DATA_LENGTH + INDEX_LENGTH
	TableRows  int64
}

// TableState — текущее состояние одной таблицы.
type TableState struct {
	Schema        string
	Name          string
	IsPartitioned bool
	Partitions    []PartitionInfo // отсортированы по LessThan ASC
}

// Inspector читает метаданные партиций из information_schema.
type Inspector struct {
	pool   *sql.DB
	schema string
}

// NewInspector принимает имя схемы (определяем из DSN отдельно — см. CurrentSchema).
func NewInspector(pool *sql.DB, schema string) *Inspector {
	return &Inspector{pool: pool, schema: schema}
}

// CurrentSchema возвращает имя текущей БД из соединения.
func CurrentSchema(ctx context.Context, pool *sql.DB) (string, error) {
	var s string
	if err := pool.QueryRowContext(ctx, "SELECT DATABASE()").Scan(&s); err != nil {
		return "", fmt.Errorf("SELECT DATABASE(): %w", err)
	}
	if s == "" {
		return "", fmt.Errorf("no current database; specify schema in DSN")
	}
	return s, nil
}

// Inspect возвращает состояние всех указанных таблиц одним запросом.
func (i *Inspector) Inspect(ctx context.Context, tables []string) ([]TableState, error) {
	if len(tables) == 0 {
		return nil, nil
	}

	// Формируем плейсхолдеры для IN (...).
	placeholders := ""
	args := []any{i.schema}
	for idx, t := range tables {
		if idx > 0 {
			placeholders += ","
		}
		placeholders += "?"
		args = append(args, t)
	}

	// Один запрос на все партиции. Если таблица не партиционирована,
	// information_schema.PARTITIONS вернёт одну строку с PARTITION_NAME = NULL —
	// её мы интерпретируем как "не партиционирована".
	query := fmt.Sprintf(`
		SELECT
			TABLE_NAME,
			PARTITION_NAME,
			PARTITION_DESCRIPTION,
			IFNULL(DATA_LENGTH, 0) + IFNULL(INDEX_LENGTH, 0) AS size_bytes,
			IFNULL(TABLE_ROWS, 0) AS table_rows
		FROM information_schema.PARTITIONS
		WHERE TABLE_SCHEMA = ?
		  AND TABLE_NAME IN (%s)
		ORDER BY TABLE_NAME, PARTITION_ORDINAL_POSITION
	`, placeholders)

	rows, err := i.pool.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query partitions: %w", err)
	}
	defer rows.Close()

	byTable := make(map[string]*TableState, len(tables))
	for _, t := range tables {
		byTable[t] = &TableState{Schema: i.schema, Name: t}
	}

	for rows.Next() {
		var (
			tableName string
			partName  sql.NullString
			partDesc  sql.NullString
			sizeBytes int64
			tableRows int64
		)
		if err := rows.Scan(&tableName, &partName, &partDesc, &sizeBytes, &tableRows); err != nil {
			return nil, fmt.Errorf("scan: %w", err)
		}
		st, ok := byTable[tableName]
		if !ok {
			continue
		}
		if !partName.Valid {
			// таблица существует, но не партиционирована
			continue
		}
		st.IsPartitioned = true

		p := PartitionInfo{
			Name:      partName.String,
			SizeBytes: sizeBytes,
			TableRows: tableRows,
		}
		if partDesc.Valid {
			if partDesc.String == "MAXVALUE" {
				p.IsMaxValue = true
			} else {
				v, perr := strconv.ParseInt(partDesc.String, 10, 64)
				if perr != nil {
					return nil, fmt.Errorf("table %s partition %s: bad PARTITION_DESCRIPTION %q: %w",
						tableName, partName.String, partDesc.String, perr)
				}
				p.LessThan = v
			}
		}
		st.Partitions = append(st.Partitions, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rows.Err: %w", err)
	}

	// Проверим что все запрошенные таблицы существуют.
	out := make([]TableState, 0, len(tables))
	for _, t := range tables {
		st := byTable[t]
		// Если таблица не существует вообще — в information_schema.PARTITIONS её не будет.
		// Проверим через TABLES.
		var exists bool
		err := i.pool.QueryRowContext(ctx, `
			SELECT 1 FROM information_schema.TABLES
			WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ?
		`, i.schema, t).Scan(&exists)
		if err == sql.ErrNoRows {
			return nil, fmt.Errorf("table %s.%s does not exist", i.schema, t)
		}
		if err != nil {
			return nil, fmt.Errorf("check table %s: %w", t, err)
		}
		out = append(out, *st)
	}
	return out, nil
}
