package partition

import (
	"testing"
	"time"
)

func TestDailyName(t *testing.T) {
	d := time.Date(2026, 5, 20, 0, 0, 0, 0, time.UTC)
	if got := DailyName(d); got != "p20260520" {
		t.Errorf("DailyName: got %s, want p20260520", got)
	}
}

func TestMonthlyName(t *testing.T) {
	m := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	if got := MonthlyName(m); got != "p202605" {
		t.Errorf("MonthlyName: got %s, want p202605", got)
	}
}

func TestDailySpec_BoundaryIsNextDay(t *testing.T) {
	// Partition for May 20 must have LessThan = May 21 00:00 UTC.
	d := time.Date(2026, 5, 20, 13, 45, 0, 0, time.UTC)
	s := DailySpec(d)
	want := time.Date(2026, 5, 21, 0, 0, 0, 0, time.UTC)
	if !s.LessThan.Equal(want) {
		t.Errorf("LessThan: got %v, want %v", s.LessThan, want)
	}
	if s.Name != "p20260520" {
		t.Errorf("Name: got %s, want p20260520", s.Name)
	}
}

func TestMonthlySpec_BoundaryIsNextMonth(t *testing.T) {
	m := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	s := MonthlySpec(m)
	want := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	if !s.LessThan.Equal(want) {
		t.Errorf("LessThan: got %v, want %v", s.LessThan, want)
	}
}

func TestDesiredDaily_CountAndRange(t *testing.T) {
	now := time.Date(2026, 5, 20, 12, 0, 0, 0, time.UTC)
	got := DesiredDaily(now, 14, 7)

	// retention=14: days May 7 through May 20 inclusive = 14 days
	// ahead=7: days May 21 through May 27 = 7 days
	// total 21 partitions
	if len(got) != 21 {
		t.Fatalf("count: got %d, want 21", len(got))
	}
	if got[0].Name != "p20260507" {
		t.Errorf("first: got %s, want p20260507", got[0].Name)
	}
	if got[len(got)-1].Name != "p20260527" {
		t.Errorf("last: got %s, want p20260527", got[len(got)-1].Name)
	}
}

func TestDesiredMonthly_CountAndRange(t *testing.T) {
	now := time.Date(2026, 5, 20, 0, 0, 0, 0, time.UTC)
	got := DesiredMonthly(now, 60, 3)

	// retention=60 months + 3 ahead = 63 partitions
	if len(got) != 63 {
		t.Fatalf("count: got %d, want 63", len(got))
	}
	// retention=60: from June 2021 (60 months back including current) through May 2026.
	// 2026-05 minus 59 months = 2021-06
	if got[0].Name != "p202106" {
		t.Errorf("first: got %s, want p202106", got[0].Name)
	}
	if got[len(got)-1].Name != "p202608" {
		t.Errorf("last: got %s, want p202608", got[len(got)-1].Name)
	}
}

func TestDesiredDaily_AcrossMonthBoundary(t *testing.T) {
	now := time.Date(2026, 6, 2, 0, 0, 0, 0, time.UTC)
	got := DesiredDaily(now, 5, 2)
	wantFirst := "p20260529" // June 2 minus 4 days = May 29
	wantLast := "p20260604"
	if got[0].Name != wantFirst {
		t.Errorf("first: got %s, want %s", got[0].Name, wantFirst)
	}
	if got[len(got)-1].Name != wantLast {
		t.Errorf("last: got %s, want %s", got[len(got)-1].Name, wantLast)
	}
}
