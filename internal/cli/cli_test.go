package cli

import (
	"bytes"
	"encoding/json"
	"math"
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
	if got := run(t, 0, "info", f, "/pda/scan/@units"); !strings.Contains(got, "value: AU") {
		t.Fatal(got)
	}
	if got := run(t, 0, "dump", f, "--json"); !strings.Contains(got, `"@units": "AU"`) {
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

func TestAnalysis(t *testing.T) {
	f := "../../testdata/tup-pda.hd5"
	run(t, 0, "verify", f)
	got := run(t, 0, "stats", f, "/pda/scan")
	if !strings.Contains(got, "mean: -0.5") || !strings.Contains(got, "stddev: 1.5") {
		t.Fatal(got)
	}
	run(t, 0, "diff", f, f, "--values", "--storage")
	other := filepath.Join(t.TempDir(), "empty.h5")
	doc := other + ".yaml"
	if err := os.WriteFile(doc, []byte(run(t, 0, "schema", f, "--defaults", "--storage")), 0600); err != nil {
		t.Fatal(err)
	}
	run(t, 0, "create", doc, other, "--set", "/pda/scan/@wavelength_nm=[190.23,191.23]")
	run(t, 0, "diff", f, other)
	if got := run(t, 1, "diff", f, other, "--values"); !strings.Contains(got, "/pda/scan") {
		t.Fatal(got)
	}
}

func TestNonfiniteValues(t *testing.T) {
	f := "../../testdata/tis-sir.hd5"
	run(t, 0, "diff", f, f, "--values")
	for _, flag := range []string{"--json", "--format=json"} {
		got := run(t, 0, "read", f, "/ms/function/1/channels/definition", flag)
		var rows []object
		if err := json.Unmarshal([]byte(got), &rows); err != nil || len(rows) != 3 ||
			rows[0]["product_mz"] != "NaN" || rows[0]["first_mz"] != 213.1022 {
			t.Fatal(got, err)
		}
	}
	v := []any{float32(math.Inf(-1)), math.Inf(1), float32(math.NaN()), uint64(math.MaxUint64)}
	if b, err := json.Marshal(jsonValue(v)); err != nil || string(b) != `["-Infinity","Infinity","NaN",18446744073709551615]` {
		t.Fatal(string(b), err)
	}
}

func TestCreationPreflight(t *testing.T) {
	dir := t.TempDir()
	doc, dest := filepath.Join(dir, "schema.yaml"), filepath.Join(dir, "file.h5")
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(doc, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(`kind: group
required: [x]
patternProperties:
  '^x': true
  'x$': {dtype: uint8, shape: [1]}
`)
	run(t, 0, "create", doc, dest, "--set", "/x=[42]")
	run(t, 0, "validate", dest, doc)
	write(`kind: group
required: [x]
properties:
  x: {dtype: float64, shape: [2], storage: {chunks: [10]}}
`)
	if got := run(t, 0, "check", doc, "--creation"); !strings.Contains(got, "ready: false") || !strings.Contains(got, "/x:") {
		t.Fatal(got)
	}
	run(t, 2, "create", doc, dest, "--dry-run")
	run(t, 2, "create", doc, dest, "--dry-run", "--set", "/x=[1,2]")
}

func TestCreate(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	doc := write("schema.yaml", `
kind: group
required: [method]
properties:
  method: {dtype: uint8, shape: [Y]}
  signals:
    kind: group
    patternProperties:
      '^s[0-9]+$':
        kind: group
        required: [data, offsets]
        properties:
          data: {dtype: float32, shape: [N, C], storage: {chunks: [2, C], unlimited: [N]}}
          offsets: {dtype: uint64, shape: [N+1]}
  pump:
    kind: group
    patternProperties:
      '^p.+$':
        dtype: float32
        shape: ['*']
        attributes:
          required: [rate]
          properties:
            rate: {dtype: uint32, shape: [], minimum: 1}
`)
	write("data.bin", "abc")
	inputs := write("in.yaml", `
dimensions:
  /signals/s2: {N: 0, C: 3}
values:
  /signals/s1/data: [[1,2],[3,4]]
  /pump/pressure: [1, 2, 3]
  /pump/pressure/@rate: 20
files:
  /method: data.bin
`)
	dest := filepath.Join(dir, "file.h5")
	args := []string{"create", doc, dest, "--inputs", inputs}
	preview := run(t, 0, append(args, "--dry-run", "--tree")...)
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatal("dry run wrote a file")
	}
	run(t, 0, args...)
	run(t, 0, "validate", dest, doc)
	run(t, 2, args...)
	for _, flag := range []string{"/signals/s1/offsets=[1,2]", "/pump/pressure/@rate=0", "/pump/bad=[1]", "/signals/s1/data=[[1],[2,3]]"} {
		run(t, 2, append(args, "--force", "--set", flag)...)
	}
	if got := run(t, 0, "read", dest, "/method"); got != "[97, 98, 99]\n" {
		t.Fatal(got)
	}
	tree := run(t, 0, "tree", dest)
	for _, output := range []string{preview, tree} {
		if !strings.HasPrefix(output, "/\n") || !strings.Contains(output, "── signals\n") || !strings.Contains(output, "── s1\n") {
			t.Fatal(output)
		}
	}
	for _, want := range []string{"float32[0, 3]", "uint64[3]", "uint64[1]", "float32[2, 2]"} {
		if !strings.Contains(tree, want) {
			t.Fatal(tree)
		}
	}
	extracted := write("new.yaml", run(t, 0, "schema", dest, "--storage", "--defaults"))
	run(t, 0, "create", extracted, dest, "--force")
	run(t, 0, "validate", dest, doc)
}
