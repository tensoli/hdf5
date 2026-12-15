package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExtractProducers(t *testing.T) {
	for _, name := range []string{"tis-mrm", "tis-profile", "tis-sir", "tup-boundary", "tup-graph", "tup-pda"} {
		t.Run(name, func(t *testing.T) {
			f := "../../testdata/" + name + ".hd5"
			doc := run(t, 0, "schema", f, "--storage", "--defaults")
			file := filepath.Join(t.TempDir(), "schema.yaml")
			if err := os.WriteFile(file, []byte(doc), 0600); err != nil {
				t.Fatal(err)
			}
			run(t, 0, "check", file)
			run(t, 0, "validate", f, file)
		})
	}
}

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
