package partition

import (
	"fmt"
	"sort"
	"time"

	"github.com/neogan74/zbx-partman/internal/config"
	"github.com/neogan74/zbx-partman/internal/db"
)

// Plan описывает что нужно сделать с одной таблицей.
type Plan struct {
	Table         string
	IsPartitioned bool               // если false — таблица не партиционирована, нужен init
	ToCreate      []PartitionSpec    // партиции для ADD PARTITION
	ToDrop        []db.PartitionInfo // партиции для DROP PARTITION
	Warnings      []string           // подозрительные ситуации (логировать, но не блокировать)
}

// Build строит план для одной таблицы.
//
// Логика:
//  1. Если таблица не партиционирована — возвращаем флаг IsPartitioned=false.
//     Apply пропустит её, оператор должен запустить init вручную.
//  2. Желаемое = DesiredDaily/Monthly (retention .. ahead).
//  3. ToCreate = желаемые партиции, которых нет в текущем состоянии (по имени).
//  4. ToDrop = текущие партиции, чья верхняя граница LessThan <= cutoff,
//     где cutoff = начало "окна хранения" (now - retention).
//     Дополнительно фильтруем по safety.min_partitions_to_keep и max_drops_per_run.
func Build(
	state db.TableState,
	group config.TableGroup,
	safety config.SafetyConfig,
	now time.Time,
) (Plan, error) {
	plan := Plan{
		Table:         state.Name,
		IsPartitioned: state.IsPartitioned,
	}
	if !state.IsPartitioned {
		plan.Warnings = append(plan.Warnings,
			fmt.Sprintf("table %s is not partitioned — run `zbx-partman init %s` first", state.Name, state.Name))
		return plan, nil
	}

	// Шаг 1: что должно быть.
	var desired []PartitionSpec
	var cutoff time.Time
	switch group.Granularity {
	case config.GranularityDaily:
		desired = DesiredDaily(now, group.RetentionDays, group.CreateAheadDays)
		// cutoff: всё что покрывает данные раньше (now - retention + 1 день).
		// Партиция считается устаревшей если её LessThan <= cutoff
		// (то есть весь её диапазон лежит до окна хранения).
		cutoff = startOfDayUTC(now).AddDate(0, 0, -group.RetentionDays+1)
	case config.GranularityMonthly:
		desired = DesiredMonthly(now, group.RetentionMonths, group.CreateAheadMonths)
		cutoff = startOfMonthUTC(now).AddDate(0, -group.RetentionMonths+1, 0)
	default:
		return plan, fmt.Errorf("unknown granularity %q", group.Granularity)
	}

	// Шаг 2: индексируем существующие партиции по имени.
	existing := make(map[string]db.PartitionInfo, len(state.Partitions))
	for _, p := range state.Partitions {
		existing[p.Name] = p
	}

	// Шаг 3: ToCreate.
	for _, spec := range desired {
		if _, ok := existing[spec.Name]; ok {
			continue
		}
		plan.ToCreate = append(plan.ToCreate, spec)
	}

	// Шаг 4: ToDrop. Идём по существующим, проверяем LessThan против cutoff.
	cutoffUnix := cutoff.Unix()
	var candidates []db.PartitionInfo
	for _, p := range state.Partitions {
		if p.IsMaxValue {
			// MAXVALUE-партицию никогда не дропаем (хотя у нас её и не должно быть).
			continue
		}
		if p.LessThan <= cutoffUnix {
			candidates = append(candidates, p)
		}
	}

	// Гарантируем что после удаления останется не меньше MinPartitionsToKeep.
	remainingAfterDrop := len(state.Partitions) - len(candidates)
	if remainingAfterDrop < safety.MinPartitionsToKeep {
		excess := safety.MinPartitionsToKeep - remainingAfterDrop
		if excess >= len(candidates) {
			plan.Warnings = append(plan.Warnings,
				fmt.Sprintf("would drop %d partitions but min_partitions_to_keep=%d prevents it",
					len(candidates), safety.MinPartitionsToKeep))
			candidates = nil
		} else {
			// Сортируем по LessThan ASC (самые старые первыми) и оставляем новые из candidates.
			sort.Slice(candidates, func(i, j int) bool {
				return candidates[i].LessThan < candidates[j].LessThan
			})
			plan.Warnings = append(plan.Warnings,
				fmt.Sprintf("trimmed drop list from %d to %d to satisfy min_partitions_to_keep",
					len(candidates), len(candidates)-excess))
			candidates = candidates[:len(candidates)-excess]
		}
	}

	// Защита от случайной массовой чистки.
	if len(candidates) > safety.MaxDropsPerRun {
		plan.Warnings = append(plan.Warnings,
			fmt.Sprintf("limiting drops from %d to max_drops_per_run=%d (next run will continue)",
				len(candidates), safety.MaxDropsPerRun))
		// Сортируем ASC чтобы дропать сначала самые старые.
		sort.Slice(candidates, func(i, j int) bool {
			return candidates[i].LessThan < candidates[j].LessThan
		})
		candidates = candidates[:safety.MaxDropsPerRun]
	}

	plan.ToDrop = candidates
	return plan, nil
}
