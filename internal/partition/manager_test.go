package partition

import (
	"strings"
	"testing"
	"time"
)

func TestBuildAddPartitionSQL(t *testing.T) {
	specs := []PartitionSpec{
		{Name: "p20260520", LessThan: time.Date(2026, 5, 21, 0, 0, 0, 0, time.UTC)},
		{Name: "p20260521", LessThan: time.Date(2026, 5, 22, 0, 0, 0, 0, time.UTC)},
	}
	got := buildAddPartitionSQL("zabbix", "history_uint", specs)
	wantParts := []string{
		"ALTER TABLE `zabbix`.`history_uint` ADD PARTITION (",
		"PARTITION `p20260520` VALUES LESS THAN (",
		"PARTITION `p20260521` VALUES LESS THAN (",
	}
	for _, w := range wantParts {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q in:\n%s", w, got)
		}
	}
	// Проверим конкретный timestamp: 2026-05-21 00:00:00 UTC = 1779321600
	if !strings.Contains(got, "1779321600") {
		t.Errorf("expected unix timestamp 1779321600 in SQL:\n%s", got)
	}
}

func TestBuildDropPartitionSQL(t *testing.T) {
	got := buildDropPartitionSQL("zabbix", "history_uint", []string{"p20260501", "p20260502"})
	want := "ALTER TABLE `zabbix`.`history_uint` DROP PARTITION `p20260501`, `p20260502`"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestBuildInitSQL(t *testing.T) {
	specs := []PartitionSpec{
		{Name: "p20260520", LessThan: time.Date(2026, 5, 21, 0, 0, 0, 0, time.UTC)},
	}
	got := buildInitSQL("zabbix", "history_uint", specs)
	if !strings.Contains(got, "PARTITION BY RANGE (clock)") {
		t.Errorf("missing PARTITION BY RANGE (clock):\n%s", got)
	}
	if !strings.Contains(got, "PARTITION `p20260520` VALUES LESS THAN (1779321600)") {
		t.Errorf("missing partition definition:\n%s", got)
	}
}
