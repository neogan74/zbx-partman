// Package partition реализует основную логику управления партициями.
package partition

import (
	"fmt"
	"time"
)

// PartitionSpec — желаемая партиция (имя + верхняя граница диапазона эксклюзивно).
type PartitionSpec struct {
	Name     string    // p20260520 для daily, p202605 для monthly
	LessThan time.Time // VALUES LESS THAN (UNIX_TIMESTAMP(<LessThan>))
}

// DailyName возвращает имя партиции для конкретного дня d.
// Партиция p20260520 покрывает данные за 2026-05-20 (LessThan = 2026-05-21 00:00).
func DailyName(d time.Time) string {
	return fmt.Sprintf("p%04d%02d%02d", d.Year(), d.Month(), d.Day())
}

// MonthlyName возвращает имя партиции для конкретного месяца m.
// Партиция p202605 покрывает данные за май 2026 (LessThan = 2026-06-01 00:00).
func MonthlyName(m time.Time) string {
	return fmt.Sprintf("p%04d%02d", m.Year(), m.Month())
}

// DailySpec строит spec для дневной партиции: покрывает день d целиком.
func DailySpec(d time.Time) PartitionSpec {
	d = startOfDayUTC(d)
	return PartitionSpec{
		Name:     DailyName(d),
		LessThan: d.AddDate(0, 0, 1),
	}
}

// MonthlySpec строит spec для месячной партиции: покрывает месяц m целиком.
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

// DesiredDaily возвращает желаемый набор дневных партиций:
// retention дней назад + сегодня + createAhead дней вперёд.
//
// Пример: now=2026-05-20, retention=14, ahead=7 →
//
//	партиции для дат 2026-05-06 ... 2026-05-27 (включительно).
func DesiredDaily(now time.Time, retentionDays, createAheadDays int) []PartitionSpec {
	now = startOfDayUTC(now)
	start := now.AddDate(0, 0, -retentionDays+1) // включая сегодня — retention дней назад
	end := now.AddDate(0, 0, createAheadDays)

	out := make([]PartitionSpec, 0, retentionDays+createAheadDays+1)
	for d := start; !d.After(end); d = d.AddDate(0, 0, 1) {
		out = append(out, DailySpec(d))
	}
	return out
}

// DesiredMonthly — то же для месячных партиций.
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
