// Package partition implements the core partition management logic.
package partition

import (
	"fmt"
	"time"
)

// PartitionSpec is a desired partition (name + exclusive upper range boundary).
type PartitionSpec struct {
	Name     string    // p20260520 for daily, p202605 for monthly
	LessThan time.Time // VALUES LESS THAN (UNIX_TIMESTAMP(<LessThan>))
}

// DailyName returns the partition name for day d.
// Partition p20260520 covers data for 2026-05-20 (LessThan = 2026-05-21 00:00).
func DailyName(d time.Time) string {
	return fmt.Sprintf("p%04d%02d%02d", d.Year(), d.Month(), d.Day())
}

// MonthlyName returns the partition name for month m.
// Partition p202605 covers data for May 2026 (LessThan = 2026-06-01 00:00).
func MonthlyName(m time.Time) string {
	return fmt.Sprintf("p%04d%02d", m.Year(), m.Month())
}

// DailySpec builds a spec for a daily partition covering the full day d.
func DailySpec(d time.Time) PartitionSpec {
	d = startOfDayUTC(d)
	return PartitionSpec{
		Name:     DailyName(d),
		LessThan: d.AddDate(0, 0, 1),
	}
}

// MonthlySpec builds a spec for a monthly partition covering the full month m.
func MonthlySpec(m time.Time) PartitionSpec {
	m = startOfMonthUTC(m)
	return PartitionSpec{
		Name:     MonthlyName(m),
		LessThan: m.AddDate(0, 1, 0),
	}
}

func startOfDayUTC(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

func startOfMonthUTC(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// DesiredDaily returns the desired set of daily partitions:
// retention days back + today + createAhead days forward.
//
// Example: now=2026-05-20, retention=14, ahead=7 →
//
//	partitions for dates 2026-05-06 ... 2026-05-27 (inclusive).
func DesiredDaily(now time.Time, retentionDays, createAheadDays int) []PartitionSpec {
	now = startOfDayUTC(now)
	start := now.AddDate(0, 0, -retentionDays+1) // including today — retention days back
	end := now.AddDate(0, 0, createAheadDays)

	out := make([]PartitionSpec, 0, retentionDays+createAheadDays+1)
	for d := start; !d.After(end); d = d.AddDate(0, 0, 1) {
		out = append(out, DailySpec(d))
	}
	return out
}

// DesiredMonthly — same as DesiredDaily but for monthly partitions.
func DesiredMonthly(now time.Time, retentionMonths, createAheadMonths int) []PartitionSpec {
	now = startOfMonthUTC(now)
	start := now.AddDate(0, -retentionMonths+1, 0)
	end := now.AddDate(0, createAheadMonths, 0)

	out := make([]PartitionSpec, 0, retentionMonths+createAheadMonths+1)
	for m := start; !m.After(end); m = m.AddDate(0, 1, 0) {
		out = append(out, MonthlySpec(m))
	}
	return out
}
