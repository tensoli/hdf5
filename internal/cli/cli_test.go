package cli

import (
	"bytes"
	"strings"
	"testing"
)

func run(t *testing.T, want int, args ...string) string {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if code := Run(args, &stdout, &stderr); code != want {
		t.Fatalf("%v: exit %d: %s %s", args, code, stderr.String(), stdout.String())
	}
	return stdout.String()
}
func TestInspection(t *testing.T) {
	f := "../../testdata/tup-pda.hd5"
	if got := run(t, 0, "read", f, "/pda/scan", "--slice", "0:2,1", "--format", "csv"); got != "-2\n-2\n" {
		t.Fatal(got)
	}
	if got := run(t, 0, "read", f, "/pda/scan/@units"); got != "AU\n" {
		t.Fatal(got)
	}
	if got := run(t, 0, "dump", f, "--limit", "0"); !strings.Contains(got, "_units: AU") || !strings.Contains(got, "float64[2, 2]") {
		t.Fatal(got)
	}
	if got := run(t, 0, "tree", "../../testdata/tis-mrm.hd5", "--fields"); !strings.Contains(got, ".ordinal") {
		t.Fatal(got)
	}
	run(t, 2, "read", f, "/pda/scan", "--slice", "0:3,:")
}
