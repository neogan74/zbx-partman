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
	// Симулируем "только что инициализированную" таблицу с одной партицией далеко в прошлом.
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
	// Должны создаваться все 21 партиция (14 retention + 7 ahead), кроме... ни одной из них
	// (p20260501 не в желаемом окне).
	if len(plan.ToCreate) != 21 {
		t.Errorf("ToCreate: got %d, want 21", len(plan.ToCreate))
	}
}

func TestBuild_OldPartitionsDropped(t *testing.T) {
	now := time.Date(2026, 5, 20, 12, 0, 0, 0, time.UTC)
	// retention=14 → cutoff = 2026-05-07 (партиции с LessThan <= cutoff устаревают)
	state := db.TableState{
		Name:          "history_uint",
		IsPartitioned: true,
	}
	// Создадим много старых партиций и парочку свежих.
	for day := 1; day <= 20; day++ {
		d := time.Date(2026, 5, day, 0, 0, 0, 0, time.UTC)
		state.Partitions = append(state.Partitions, db.PartitionInfo{
			Name:     DailyName(d),
			LessThan: d.AddDate(0, 0, 1).Unix(),
		})
	}

	safety := defaultSafety()
	safety.MaxDropsPerRun = 100 // снимем лимит
	plan, err := Build(state, dailyGroup(), safety, now)
	if err != nil {
		t.Fatal(err)
	}

	if len(plan.ToDrop) == 0 {
		t.Fatal("expected some partitions to drop")
	}
	// Самая свежая из удаляемых не должна попадать в окно retention.
	// cutoff = 2026-05-07; всё с LessThan <= cutoff устарело.
	// partition p20260506 имеет LessThan = 2026-05-07 → должна быть удалена.
	// partition p20260507 имеет LessThan = 2026-05-08 → должна остаться.
	for _, p := range plan.ToDrop {
		if p.Name == "p20260507" {
			t.Errorf("p20260507 should be kept (in retention window)")
		}
	}
	// Проверим что p20260506 удаляется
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
	// 30 очень старых партиций.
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
	// Удалять должны самые старые.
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
	// Только 2 партиции, обе старые.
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
	// Все партиции в кандидатах на удаление, но удалить их нельзя
	// (после удаления останется 0, меньше min=3).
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
	// Если состояние уже соответствует желаемому — ToCreate и ToDrop должны быть пустыми.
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
