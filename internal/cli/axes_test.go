package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDatasetAxes(t *testing.T) {
	dir := t.TempDir()
	schema := filepath.Join(dir, "axes.yaml")
	file := filepath.Join(dir, "coordinates.h5")
	doc := `
kind: group
required: [time, wavelength, index, data]
properties:
  time:
    dtype: float64
    shape: [4]
    scale: time
    attributes:
      required: [units]
      properties:
        units: {dtype: string, shape: [], default: s}
  wavelength: {dtype: float32, shape: [3], scale: wavelength}
  index: {dtype: int64, shape: [3], scale: index}
  data:
    dtype: float64
    shape: [4, 3]
    axes:
      - {label: time, scales: [/time]}
      - {label: wavelength, scales: [/wavelength, /index]}
`
	if err := os.WriteFile(schema, []byte(doc), 0600); err != nil {
		t.Fatal(err)
	}
	run(t, 0, "create", schema, file,
		"--set", "/time=[0.05,0.10,0.15,0.20]",
		"--set", "/wavelength=[213.7,214.33,214.42]",
		"--set", "/index=[9007199254740995,9007199254740994,9007199254740993]")
	got := run(t, 0, "axes", file, "/data")
	for _, want := range []string{"float64[4, 3]", "/time", "/wavelength", "variable", "0.09..0.63", "9007199254740993", "9007199254740995"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %s in %s", want, got)
		}
	}
	var axes json.RawMessage
	for _, cmd := range []string{"axes", "info"} {
		raw := run(t, 0, cmd, file, "/data", "--json")
		var output struct {
			Axes json.RawMessage `json:"axes"`
		}
		if err := json.Unmarshal([]byte(raw), &output); err != nil {
			t.Fatal(err)
		}
		if axes != nil && string(axes) != string(output.Axes) {
			t.Fatalf("different axes: %s / %s", axes, output.Axes)
		}
		axes = output.Axes
	}
	var rows []struct {
		Axis           int
		Dataset, Units string
		Step           any
		StepMin        float64 `json:"step_min"`
		StepMax        float64 `json:"step_max"`
	}
	if err := json.Unmarshal(axes, &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || rows[0].Step != 0.05 || rows[0].Units != "s" || rows[1].Step != "variable" || rows[1].StepMin != 0.09 || rows[1].StepMax != 0.63 || rows[2].Axis != 1 || rows[2].Dataset != "/index" || rows[2].Step != float64(-1) {
		t.Fatal(string(axes))
	}
	yaml := run(t, 0, "info", file, "/data")
	if !strings.Contains(yaml, "step_min: 0.09") || !strings.Contains(yaml, "step: -1") {
		t.Fatal(yaml)
	}
}

func TestShellAxes(t *testing.T) {
	const file = "../../testdata/tup-pda.hd5"
	got, err := runScript(t, "axes scan\n", file, "--cd", "/pda")
	if err != nil || got != run(t, 0, "axes", file, "/pda/scan") || !strings.Contains(got, "Length") {
		t.Fatal(err, got)
	}
	if strings.Contains(got, "wavelength_nm") {
		t.Fatal("reported an attribute as an attached scale")
	}
	run(t, 2, "axes", file, "/pda")
	run(t, 2, "axes", file, "pda/scan")
}
