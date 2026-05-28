package partition

import (
	"testing"
	"time"

	"github.com/neogan74/zbx-partman/internal/config"
	"github.com/neogan74/zbx-partman/internal/db"
)

func dailyGroup() config.TableGroup {
	return config.TableGroup{
		Names:           []string{"history_uint"},
		Granularity:     config.GranularityDaily,
		RetentionDays:   14,
		CreateAheadDays: 7,
	}
}

func defaultSafety() config.SafetyConfig {
	return config.SafetyConfig{
		MinPartitionsToKeep: 3,
		MaxDropsPerRun:      10,
	}
}

func TestBuild_NotPartitioned(t *testing.T) {
	state := db.TableState{Name: "history_uint", IsPartitioned: false}
	plan, err := Build(state, dailyGroup(), defaultSafety(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if plan.IsPartitioned {
		t.Error("expected IsPartitioned=false")
	}
	if len(plan.Warnings) == 0 {
		t.Error("expected warning about non-partitioned table")
	}
}

func TestBuild_FreshTable_CreatesAllPartitions(t *testing.T) {
	// Simulate a "freshly initialized" table with one partition far in the past.
	now := time.Date(2026, 5, 20, 12, 0, 0, 0, time.UTC)
	state := db.TableState{
		Name:          "history_uint",
		IsPartitioned: true,
		Partitions: []db.PartitionInfo{
			{Name: "p20260501", LessThan: time.Date(2026, 5, 2, 0, 0, 0, 0, time.UTC).Unix()},
		},
	}
	plan, err := Build(state, dailyGroup(), defaultSafety(), now)
	if err != nil {
		t.Fatal(err)
	}
	// All 21 partitions should be created (14 retention + 7 ahead); p20260501 is outside the desired window.
	if len(plan.ToCreate) != 21 {
		t.Errorf("ToCreate: got %d, want 21", len(plan.ToCreate))
	}
}

func TestBuild_OldPartitionsDropped(t *testing.T) {
	now := time.Date(2026, 5, 20, 12, 0, 0, 0, time.UTC)
	// retention=14 → cutoff = 2026-05-07 (partitions with LessThan <= cutoff are expired)
	state := db.TableState{
		Name:          "history_uint",
		IsPartitioned: true,
	}
	// Create many old partitions and a couple of recent ones.
	for day := 1; day <= 20; day++ {
		d := time.Date(2026, 5, day, 0, 0, 0, 0, time.UTC)
		state.Partitions = append(state.Partitions, db.PartitionInfo{
			Name:     DailyName(d),
			LessThan: d.AddDate(0, 0, 1).Unix(),
		})
	}

	safety := defaultSafety()
	safety.MaxDropsPerRun = 100 // remove the limit
	plan, err := Build(state, dailyGroup(), safety, now)
	if err != nil {
		t.Fatal(err)
	}

	if len(plan.ToDrop) == 0 {
		t.Fatal("expected some partitions to drop")
	}
	// The newest dropped partition must not fall inside the retention window.
	// cutoff = 2026-05-07; everything with LessThan <= cutoff is expired.
	// partition p20260506 has LessThan = 2026-05-07 → must be dropped.
	// partition p20260507 has LessThan = 2026-05-08 → must be kept.
	for _, p := range plan.ToDrop {
		if p.Name == "p20260507" {
			t.Errorf("p20260507 should be kept (in retention window)")
		}
	}
	// Verify that p20260506 is dropped
	found506 := false
	for _, p := range plan.ToDrop {
		if p.Name == "p20260506" {
			found506 = true
		}
	}
	if !found506 {
		t.Error("p20260506 should be dropped")
	}
}

func TestBuild_MaxDropsPerRunLimit(t *testing.T) {
	now := time.Date(2026, 5, 20, 0, 0, 0, 0, time.UTC)
	state := db.TableState{
		Name:          "history_uint",
		IsPartitioned: true,
	}
	// 30 very old partitions.
	for day := 1; day <= 30; day++ {
		d := time.Date(2025, 1, day, 0, 0, 0, 0, time.UTC)
		state.Partitions = append(state.Partitions, db.PartitionInfo{
			Name:     DailyName(d),
			LessThan: d.AddDate(0, 0, 1).Unix(),
		})
	}

	safety := defaultSafety()
	safety.MaxDropsPerRun = 5
	plan, err := Build(state, dailyGroup(), safety, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.ToDrop) != 5 {
		t.Errorf("ToDrop: got %d, want 5 (max_drops_per_run)", len(plan.ToDrop))
	}
	// The oldest partitions must be dropped first.
	if plan.ToDrop[0].Name != "p20250101" {
		t.Errorf("oldest to drop: got %s, want p20250101", plan.ToDrop[0].Name)
	}
}

func TestBuild_MinPartitionsToKeep(t *testing.T) {
	now := time.Date(2026, 5, 20, 0, 0, 0, 0, time.UTC)
	state := db.TableState{
		Name:          "history_uint",
		IsPartitioned: true,
	}
	// Only 2 partitions, both old.
	for day := 1; day <= 2; day++ {
		d := time.Date(2025, 1, day, 0, 0, 0, 0, time.UTC)
		state.Partitions = append(state.Partitions, db.PartitionInfo{
			Name:     DailyName(d),
			LessThan: d.AddDate(0, 0, 1).Unix(),
		})
	}

	safety := defaultSafety() // min=3
	plan, err := Build(state, dailyGroup(), safety, now)
	if err != nil {
		t.Fatal(err)
	}
	// All partitions are drop candidates, but they cannot be dropped
	// (0 would remain after, which is less than min=3).
	if len(plan.ToDrop) != 0 {
		t.Errorf("ToDrop: got %d, want 0 (min_partitions_to_keep)", len(plan.ToDrop))
	}
	if len(plan.Warnings) == 0 {
		t.Error("expected warning about min_partitions_to_keep")
	}
}

func TestBuild_MaxValuePartitionNeverDropped(t *testing.T) {
	now := time.Date(2026, 5, 20, 0, 0, 0, 0, time.UTC)
	state := db.TableState{
		Name:          "history_uint",
		IsPartitioned: true,
		Partitions: []db.PartitionInfo{
			{Name: "p_old", LessThan: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC).Unix()},
			{Name: "p20260520", LessThan: time.Date(2026, 5, 21, 0, 0, 0, 0, time.UTC).Unix()},
			{Name: "p_max", IsMaxValue: true},
		},
	}
	safety := defaultSafety()
	safety.MaxDropsPerRun = 100
	plan, _ := Build(state, dailyGroup(), safety, now)
	for _, p := range plan.ToDrop {
		if p.IsMaxValue {
			t.Error("MAXVALUE partition must never be in ToDrop")
		}
	}
}

func TestBuild_IdempotentRun(t *testing.T) {
	// If state already matches desired — ToCreate and ToDrop must be empty.
	now := time.Date(2026, 5, 20, 12, 0, 0, 0, time.UTC)
	desired := DesiredDaily(now, 14, 7)
	state := db.TableState{
		Name:          "history_uint",
		IsPartitioned: true,
	}
	for _, spec := range desired {
		state.Partitions = append(state.Partitions, db.PartitionInfo{
			Name:     spec.Name,
			LessThan: spec.LessThan.Unix(),
		})
	}
	plan, err := Build(state, dailyGroup(), defaultSafety(), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.ToCreate) != 0 {
		t.Errorf("ToCreate: got %d, want 0 (idempotent)", len(plan.ToCreate))
	}
	if len(plan.ToDrop) != 0 {
		t.Errorf("ToDrop: got %d, want 0 (idempotent)", len(plan.ToDrop))
	}
}
