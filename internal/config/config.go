// Package config loads and validates the YAML configuration for zbx-partman.
package config

import (
	"fmt"
	"os"
	"time"

	"gopkg.in/yaml.v3"
)

// Granularity определяет шаг партиционирования.
type Granularity string

const (
	GranularityDaily   Granularity = "daily"
	GranularityMonthly Granularity = "monthly"
)

// Config — корневая структура конфигурации.
type Config struct {
	Database DatabaseConfig        `yaml:"database"`
	Tables   map[string]TableGroup `yaml:"tables"`
	Safety   SafetyConfig          `yaml:"safety"`
	Logging  LoggingConfig         `yaml:"logging"`
	Metrics  MetricsConfig         `yaml:"metrics"`
}

type DatabaseConfig struct {
	DSN            string        `yaml:"dsn"`
	ConnectTimeout time.Duration `yaml:"connect_timeout"`
	QueryTimeout   time.Duration `yaml:"query_timeout"`
}

// TableGroup описывает группу таблиц с одинаковой стратегией партиционирования.
type TableGroup struct {
	Names       []string    `yaml:"names"`
	Granularity Granularity `yaml:"granularity"`

	// для daily — учитываются только *_days, для monthly — только *_months.
	// Чтобы не плодить структур, держим оба поля и валидируем по Granularity.
	RetentionDays     int `yaml:"retention_days,omitempty"`
	CreateAheadDays   int `yaml:"create_ahead_days,omitempty"`
	RetentionMonths   int `yaml:"retention_months,omitempty"`
	CreateAheadMonths int `yaml:"create_ahead_months,omitempty"`
}

type SafetyConfig struct {
	MinPartitionsToKeep int  `yaml:"min_partitions_to_keep"`
	MaxDropsPerRun      int  `yaml:"max_drops_per_run"`
	DryRun              bool `yaml:"dry_run"`
}

type LoggingConfig struct {
	Level  string `yaml:"level"`
	Format string `yaml:"format"`
}

type MetricsConfig struct {
	Enabled bool   `yaml:"enabled"`
	Listen  string `yaml:"listen"`
}

// Load читает YAML-файл и валидирует его.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}

	var c Config
	if err := yaml.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}

	if err := c.validate(); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}
	c.applyDefaults()
	return &c, nil
}

func (c *Config) applyDefaults() {
	if c.Database.ConnectTimeout == 0 {
		c.Database.ConnectTimeout = 10 * time.Second
	}
	if c.Database.QueryTimeout == 0 {
		c.Database.QueryTimeout = 10 * time.Minute
	}
	if c.Safety.MinPartitionsToKeep == 0 {
		c.Safety.MinPartitionsToKeep = 3
	}
	if c.Safety.MaxDropsPerRun == 0 {
		c.Safety.MaxDropsPerRun = 5
	}
	if c.Logging.Level == "" {
		c.Logging.Level = "info"
	}
	if c.Logging.Format == "" {
		c.Logging.Format = "json"
	}
}

func (c *Config) validate() error {
	if c.Database.DSN == "" {
		return fmt.Errorf("database.dsn is required")
	}
	if len(c.Tables) == 0 {
		return fmt.Errorf("at least one table group required")
	}
	for groupName, g := range c.Tables {
		if len(g.Names) == 0 {
			return fmt.Errorf("group %q: names is empty", groupName)
		}
		switch g.Granularity {
		case GranularityDaily:
			if g.RetentionDays <= 0 {
				return fmt.Errorf("group %q: retention_days must be > 0", groupName)
			}
			if g.CreateAheadDays <= 0 {
				return fmt.Errorf("group %q: create_ahead_days must be > 0", groupName)
			}
		case GranularityMonthly:
			if g.RetentionMonths <= 0 {
				return fmt.Errorf("group %q: retention_months must be > 0", groupName)
			}
			if g.CreateAheadMonths <= 0 {
				return fmt.Errorf("group %q: create_ahead_months must be > 0", groupName)
			}
		default:
			return fmt.Errorf("group %q: unknown granularity %q (use daily|monthly)",
				groupName, g.Granularity)
		}
	}
	return nil
}
