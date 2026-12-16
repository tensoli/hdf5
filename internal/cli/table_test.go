package cli

import (
	"strings"
	"testing"
)

func TestTableRecords(t *testing.T) {
	const file = "../../testdata/tis-mrm.hd5"
	const path = "/ms/function/1/channels/definition"
	got := run(t, 0, "table", file, path, "--field", "product_mz,ordinal", "--slice", "1:2", "--types", "--all")
	flat := strings.Join(strings.Fields(got), " ")
	if !strings.Contains(flat, "# product_mz ordinal float64 uint32") || !strings.Contains(flat, "1 28 2") || strings.ContainsAny(got, "\x1b") || strings.Contains(got, "first_mz") {
		t.Fatal(got)
	}
	got = run(t, 0, "table", file, path, "--width", "16", "--limit", "1", "--ascii", "--color", "always")
	if !strings.Contains(got, "2 hidden") || !strings.Contains(got, "\n~\n") || strings.ContainsAny(got, "\x1b×─") {
		t.Fatal(got)
	}
	for _, opts := range [][]string{{"--field", "absent"}, {"--field", "ordinal,ordinal"}, {"--limit", "-1"}, {"--all", "--limit", "1"}, {"--json"}, {"--color", "yes"}} {
		run(t, 2, append([]string{"table", file, path}, opts...)...)
	}
}

func TestTableArrays(t *testing.T) {
	const file = "../../testdata/tup-boundary.hd5"
	got := run(t, 0, "table", file, "/pda/scan", "--slice", "0:129:2,0", "--limit", "3", "--width", "80")
	flat := strings.Join(strings.Fields(got), " ")
	if !strings.Contains(flat, "0 0.6666666666666667 2 ") || !strings.Contains(flat, "⋮ 128 43.333333366666665 65 rows × 1 field") {
		t.Fatal(got)
	}
	got = run(t, 0, "table", file, "/pda/channel_1", "--slice", "1:3", "--color", "always")
	if !strings.Contains(got, "\x1b[") || !strings.Contains(got, "value") {
		t.Fatal(got)
	}
	got = run(t, 0, "table", file, "/pda/channel_1", "--slice", "1:1")
	if !strings.Contains(got, "0 rows") {
		t.Fatal(got)
	}
	run(t, 2, "table", file, "/pda/scan", "--field", "a")
}

func TestTableGroups(t *testing.T) {
	got := run(t, 0, "table", "../../testdata/tis-profile.hd5", "/ms/events", "--field", "scans_received,event_id", "--all")
	flat := strings.Join(strings.Fields(got), " ")
	if !strings.Contains(flat, "# scans_received event_id") || !strings.Contains(flat, "0 3 26") {
		t.Fatal(got)
	}
	run(t, 2, "table", "../../testdata/tup-graph.hd5", "/sm")
	run(t, 0, "table", "../../testdata/tup-graph.hd5", "/sm", "--field", "sample_pressure")
}

func TestTableTimeAndWidth(t *testing.T) {
	v := tableView{tableOptions: tableOptions{width: 40}, columns: []tableColumn{
		{name: "#", cells: []string{"0", "1"}},
		{name: "at", dtype: "string", cells: []string{"2026-12-11T16:38:17.0631Z", "2026-12-11T16:38:17.063346Z"}},
		{name: "event", dtype: "string", cells: []string{"測定\n\x1b", "ok"}},
	}}
	cols, date := v.layout()
	if date != "2026-12-11 UTC" || cols[1].cells[0] != "16:38:17.063100" || cols[2].width != 6 || cols[2].cells[0] != "測定??" {
		t.Fatal(cols, date)
	}
	c := tableColumn{dtype: "string", cells: []string{"2026-12-11T16:38:17Z", "2026-12-11T17:38:17+01:00"}}
	c.compact("")
	if c.date != "" {
		t.Fatal("mixed offsets lost")
	}
}
