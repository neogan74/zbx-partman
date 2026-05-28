package partition

import (
	"fmt"
	"sort"
	"time"

	"github.com/neogan74/zbx-partman/internal/config"
	"github.com/neogan74/zbx-partman/internal/db"
)

// Plan describes what needs to be done for a single table.
type Plan struct {
	Table         string
	IsPartitioned bool               // if false — table is not partitioned, init is required
	ToCreate      []PartitionSpec    // partitions to ADD PARTITION
	ToDrop        []db.PartitionInfo // partitions to DROP PARTITION
	Warnings      []string           // suspicious situations (log but do not block)
}

// Build constructs a plan for a single table.
//
// Logic:
//  1. If the table is not partitioned — return IsPartitioned=false.
//     Apply will skip it; the operator must run init manually.
//  2. Desired = DesiredDaily/Monthly (retention .. ahead).
//  3. ToCreate = desired partitions not present in current state (by name).
//  4. ToDrop = current partitions whose upper boundary LessThan <= cutoff,
//     where cutoff = start of the "retention window" (now - retention).
//     Additionally filtered by safety.min_partitions_to_keep and max_drops_per_run.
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

	// Step 1: what should exist.
	var desired []PartitionSpec
	var cutoff time.Time
	switch group.Granularity {
	case config.GranularityDaily:
		desired = DesiredDaily(now, group.RetentionDays, group.CreateAheadDays)
		// cutoff: everything covering data before (now - retention + 1 day).
		// A partition is considered expired if its LessThan <= cutoff
		// (i.e. its entire range lies before the retention window).
		cutoff = startOfDayUTC(now).AddDate(0, 0, -group.RetentionDays+1)
	case config.GranularityMonthly:
		desired = DesiredMonthly(now, group.RetentionMonths, group.CreateAheadMonths)
		cutoff = startOfMonthUTC(now).AddDate(0, -group.RetentionMonths+1, 0)
	default:
		return plan, fmt.Errorf("unknown granularity %q", group.Granularity)
	}

	// Step 2: index existing partitions by name.
	existing := make(map[string]db.PartitionInfo, len(state.Partitions))
	for _, p := range state.Partitions {
		existing[p.Name] = p
	}

	// Step 3: ToCreate.
	for _, spec := range desired {
		if _, ok := existing[spec.Name]; ok {
			continue
		}
		plan.ToCreate = append(plan.ToCreate, spec)
	}

	// Step 4: ToDrop. Iterate over existing partitions, check LessThan against cutoff.
	cutoffUnix := cutoff.Unix()
	var candidates []db.PartitionInfo
	for _, p := range state.Partitions {
		if p.IsMaxValue {
			// Never drop a MAXVALUE partition (though we shouldn't have one).
			continue
		}
		if p.LessThan <= cutoffUnix {
			candidates = append(candidates, p)
		}
	}

	// Ensure at least MinPartitionsToKeep partitions remain after deletion.
	remainingAfterDrop := len(state.Partitions) - len(candidates)
	if remainingAfterDrop < safety.MinPartitionsToKeep {
		excess := safety.MinPartitionsToKeep - remainingAfterDrop
		if excess >= len(candidates) {
			plan.Warnings = append(plan.Warnings,
				fmt.Sprintf("would drop %d partitions but min_partitions_to_keep=%d prevents it",
					len(candidates), safety.MinPartitionsToKeep))
			candidates = nil
		} else {
			// Sort by LessThan ASC (oldest first) and keep the newer candidates.
			sort.Slice(candidates, func(i, j int) bool {
				return candidates[i].LessThan < candidates[j].LessThan
			})
			plan.Warnings = append(plan.Warnings,
				fmt.Sprintf("trimmed drop list from %d to %d to satisfy min_partitions_to_keep",
					len(candidates), len(candidates)-excess))
			candidates = candidates[:len(candidates)-excess]
		}
	}

	// Guard against accidental mass deletion.
	if len(candidates) > safety.MaxDropsPerRun {
		plan.Warnings = append(plan.Warnings,
			fmt.Sprintf("limiting drops from %d to max_drops_per_run=%d (next run will continue)",
				len(candidates), safety.MaxDropsPerRun))
		// Sort ASC to drop the oldest partitions first.
		sort.Slice(candidates, func(i, j int) bool {
			return candidates[i].LessThan < candidates[j].LessThan
		})
		candidates = candidates[:safety.MaxDropsPerRun]
	}

	plan.ToDrop = candidates
	return plan, nil
}
