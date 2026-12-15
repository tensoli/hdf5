package hdf5_test

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tensoli/hdf5"
)

func TestOpaque(t *testing.T) {
	var doc map[string]any
	if err := json.Unmarshal([]byte(`{"required":["token","key"],"properties":{
		"token":{"kind":"datatype","dtype":{"type":"opaque","size":2,"tag":"token"}},
		"key":{"shape":[],"dtype":{"committed":"/token"}}
	}}`), &doc); err != nil {
		t.Fatal(err)
	}
	v := &hdf5.Values{Type: hdf5.Datatype{Class: "opaque", Size: 2, Tag: "token"}, Raw: []byte{0x12, 0x34}}
	file, src := createdSource(t, doc, hdf5.Inputs{Values: map[string]*hdf5.Values{"/key": v}, LinkOrder: map[string][]string{"/": {"token", "key"}}})
	r, err := hdf5.Inspect(src, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	got, err := r.Read("/key", nil, 1<<20)
	if err != nil || got.Type.Tag != "token" || got.Type.Size != 2 || !bytes.Equal(got.Raw, v.Raw) {
		t.Fatal(got, err)
	}
	for _, tc := range []struct {
		dtype any
		valid bool
	}{
		{"opaque", true},
		{map[string]any{"type": "opaque", "size": 2}, true},
		{map[string]any{"type": "opaque", "size": 1}, false},
		{map[string]any{"type": "opaque", "tag": ""}, false},
		{map[string]any{"type": "opaque", "tag": "other"}, false},
	} {
		s, err := hdf5.Compile(map[string]any{"properties": map[string]any{"key": map[string]any{"dtype": tc.dtype}}})
		if err != nil {
			t.Fatal(err)
		}
		if err = s.Validate(src); (err == nil) != tc.valid {
			t.Fatal(tc, err)
		}
	}
	t.Run("ncdump", func(t *testing.T) {
		if _, err := exec.LookPath("ncdump"); err != nil {
			t.Skip(err)
		}
		out, err := exec.Command("ncdump", file).CombinedOutput()
		text := strings.Join(strings.Fields(string(out)), " ")
		for _, want := range []string{"opaque(2) token", "token key ;", "key = 0X1234 ;"} {
			if err != nil || !strings.Contains(text, want) {
				t.Fatalf("%v: missing %q: %s", err, want, text)
			}
		}
	})
	t.Run("h5dump", func(t *testing.T) {
		if _, err := exec.LookPath("h5dump"); err != nil {
			t.Skip(err)
		}
		out, err := exec.Command("h5dump", "-H", file).CombinedOutput()
		if err != nil || !bytes.Contains(out, []byte(`OPAQUE_TAG "token"`)) {
			t.Fatalf("%v: %s", err, out)
		}
		p := filepath.Join(t.TempDir(), "key")
		out, err = exec.Command("h5dump", "-d", "/key", "-b", "FILE", "-o", p, file).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		raw, err := os.ReadFile(p)
		if err != nil || !bytes.Equal(raw, v.Raw) {
			t.Fatal(raw, err)
		}
	})
	t.Run("h5repack", func(t *testing.T) {
		if _, err := exec.LookPath("h5repack"); err != nil {
			t.Skip(err)
		}
		p := filepath.Join(t.TempDir(), "repacked.h5")
		if out, err := exec.Command("h5repack", "-L", file, p).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		r, err := hdf5.Inspect(hdf5.Source{Reader: bytes.NewReader(b), Size: uint64(len(b)), Limit: 1 << 20}, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		x, err := r.Read("/key", nil, 1<<20)
		if err != nil || x.Type.Tag != "token" || !bytes.Equal(x.Raw, v.Raw) {
			t.Fatal(x, err)
		}
	})
}

func TestOpaqueFields(t *testing.T) {
	for _, tag := range []string{"", "12345678", strings.Repeat("x", 248)} {
		dtype := map[string]any{"type": "opaque", "size": 3, "tag": tag}
		record := map[string]any{"type": "compound", "fields": map[string]any{"key": dtype, "status": map[string]any{"type": "enum", "base": "int16", "members": map[string]any{"off": -1, "on": 1}}}}
		_, src := createdSource(t, map[string]any{"required": []any{"x"}, "properties": map[string]any{"x": map[string]any{"dtype": record, "shape": []any{2}}}}, hdf5.Inputs{})
		r, err := hdf5.Inspect(src, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		o, err := r.Lookup("/x")
		if err != nil {
			t.Fatal(err)
		}
		dt := o.Dataset.Type
		if dt.Size != 5 || len(dt.Fields) != 2 || dt.Fields[0].Type.Tag != tag || dt.Fields[1].Offset != 3 || dt.Fields[1].Type.Members["off"] != 65535 {
			t.Fatal(dt)
		}
	}
	for _, bad := range []map[string]any{{"size": 0}, {"size": 1 << 32}, {"tag": "bad\x00tag"}, {"tag": strings.Repeat("a", 249)}, {"tag": 1}} {
		bad["type"] = "opaque"
		if _, err := hdf5.Compile(map[string]any{"dtype": bad}); err == nil {
			t.Fatal(bad)
		}
	}
}
