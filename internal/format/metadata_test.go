package format

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func inspectFile(t *testing.T, path string) *Metadata {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	m, err := Inspect(Source{f, uint64(info.Size()), 1 << 20}, 4<<20)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func at(t *testing.T, m *Metadata, path string) *Object {
	t.Helper()
	o := m.Objects[m.Root]
	for name := range strings.SplitSeq(strings.Trim(path, "/"), "/") {
		if name == "" {
			continue
		}
		link, ok := o.Links[name]
		if !ok || m.Objects[link.Address] == nil {
			t.Fatal("missing", path)
		}
		o = m.Objects[link.Address]
	}
	return o
}

func TestInspect(t *testing.T) {
	counts := map[string]int{"tis-mrm": 10, "tis-profile": 95, "tis-sir": 59, "tup-pda": 4, "tup-boundary": 4, "tup-graph": 6}
	for _, tc := range fixtures {
		t.Run(tc.name, func(t *testing.T) {
			m := inspectFile(t, fixturePath(tc.name))
			if m.Root != tc.root || len(m.Objects) != counts[tc.name] {
				t.Fatalf("root %d, objects %d", m.Root, len(m.Objects))
			}
			switch tc.name {
			case "tis-sir", "tis-mrm":
				ds := at(t, m, "/ms/function/1/channels/definition").Dataset
				if ds.Type.Size != 20 || len(ds.Type.Fields) != 3 || ds.Type.Fields[2].Offset != 12 || ds.Type.Fields[2].Name != "product_mz" {
					t.Fatal(ds.Type)
				}
				if tc.name == "tis-sir" && !slices.Equal(m.Objects[m.Root].Attributes["name"].Strings, []string{"sir"}) {
					t.Fatal("SIR name")
				}
			case "tis-profile":
				ds := at(t, m, "/ms/raw").Dataset
				if ds.Type.Class != "vlen" || ds.Type.Base.Class != "uint" || ds.Type.Base.Size != 1 || ds.Space.Max[0] != Undefined {
					t.Fatal(ds)
				}
			case "tup-graph":
				if !slices.Equal(at(t, m, "/sm/sample_temperature").Attributes["units"].Strings, []string{"°C"}) {
					t.Fatal("UTF-8 units")
				}
			default:
				o := at(t, m, "/pda/scan")
				f := o.Dataset.Filters
				if len(f) != 3 || f[0].ID != 6 || f[0].Parameters[1] != 7 || f[1].ID != 2 || f[2].ID != 1 || f[2].Parameters[0] != 4 {
					t.Fatal(f)
				}
				if a := o.Attributes["wavelength_nm"]; len(a.Raw) != 8 || !slices.Equal(a.Space.Shape, []uint64{2}) {
					t.Fatal(a)
				}
			}
		})
	}
}

type refDim struct {
	Size uint64 `xml:"DimSize,attr"`
	Max  string `xml:"MaxDimSize,attr"`
}
type refValue struct {
	Name    string   `xml:"Name,attr"`
	Dims    []refDim `xml:"Dataspace>SimpleDataspace>Dimension"`
	Integer *struct {
		Size   uint64 `xml:"Size,attr"`
		Signed bool   `xml:"Sign,attr"`
	} `xml:"DataType>AtomicType>IntegerType"`
	Float *struct {
		Size uint64 `xml:"Size,attr"`
	} `xml:"DataType>AtomicType>FloatType"`
	String *struct {
		Size string `xml:"StrSize,attr"`
	} `xml:"DataType>AtomicType>StringType"`
	Compound []struct {
		Name string `xml:"FieldName,attr"`
	} `xml:"DataType>CompoundType>Field"`
	VLen *struct{} `xml:"DataType>VLType"`
}
type refObject struct {
	refValue
	Path     string      `xml:"H5Path,attr"`
	Children []refObject `xml:"Group"`
	Datasets []refObject `xml:"Dataset"`
	Attrs    []refValue  `xml:"Attribute"`
	Chunks   []refDim    `xml:"StorageLayout>ChunkedLayout>ChunkDimension"`
}

func (v refValue) compare(t *testing.T, path string, dt Datatype, s Dataspace) {
	t.Helper()
	if s.Null || len(s.Shape) != len(v.Dims) {
		t.Fatalf("%s: shape %v, expected %v", path, s, v.Dims)
	}
	for i, dim := range v.Dims {
		maximum := strconv.FormatUint(s.Max[i], 10)
		if s.Max[i] == Undefined {
			maximum = "UNLIMITED"
		}
		if dim.Size != s.Shape[i] || dim.Max != maximum {
			t.Fatalf("%s: dimension %d, got %v want %v", path, i, s, dim)
		}
	}
	var class string
	size := dt.Size
	switch {
	case v.Integer != nil:
		class, size = "uint", v.Integer.Size
		if v.Integer.Signed {
			class = "int"
		}
	case v.Float != nil:
		class, size = "float", v.Float.Size
	case v.String != nil:
		class = "string"
		want := strconv.FormatUint(dt.Size, 10)
		if dt.Variable {
			want = "H5T_VARIABLE"
		}
		if v.String.Size != want {
			t.Fatalf("%s: expected string size %s, got %s", path, v.String.Size, want)
		}
	case v.VLen != nil:
		class = "vlen"
	case len(v.Compound) > 0:
		class = "compound"
		if len(v.Compound) != len(dt.Fields) {
			t.Fatal(path, "compound field count")
		}
		for i, f := range v.Compound {
			if dt.Fields[i].Name != f.Name {
				t.Fatal(path, f.Name)
			}
		}
	default:
		t.Fatal(path, "unknown reference datatype")
	}
	if class != dt.Class || size != dt.Size {
		t.Fatalf("%s: got %v want %s[%d]", path, dt, class, size)
	}
}

func (ref refObject) compare(t *testing.T, m *Metadata, dataset bool) {
	t.Helper()
	o := at(t, m, ref.Path)
	if (o.Dataset != nil) != dataset || len(o.Links) != len(ref.Children)+len(ref.Datasets) || len(o.Attributes) != len(ref.Attrs) {
		t.Fatal(ref.Path, "object kind, child or attribute count differs")
	}
	for _, a := range ref.Attrs {
		attr, ok := o.Attributes[a.Name]
		if !ok {
			t.Fatal(ref.Path, "missing attribute", a.Name)
		}
		a.compare(t, ref.Path+"/@"+a.Name, attr.Type, attr.Space)
	}
	if ds := o.Dataset; ds != nil {
		ref.refValue.compare(t, ref.Path, ds.Type, ds.Space)
		if len(ds.Chunks) != len(ref.Chunks) {
			t.Fatal(ref.Path, "layout differs")
		}
		for i, c := range ref.Chunks {
			if ds.Chunks[i] != c.Size {
				t.Fatal(ref.Path, "chunk dimension", i)
			}
		}
	}
	for _, g := range ref.Children {
		g.compare(t, m, false)
	}
	for _, ds := range ref.Datasets {
		ds.compare(t, m, true)
	}
}

func TestReferenceHierarchy(t *testing.T) {
	for _, tc := range fixtures {
		t.Run(tc.name, func(t *testing.T) {
			path := fixturePath(tc.name)
			var doc struct {
				Root refObject `xml:"RootGroup"`
			}
			if err := xml.Unmarshal(referenceTool(t, "h5dump", "-x", "-H", path), &doc); err != nil {
				t.Fatal(err)
			}
			doc.Root.compare(t, inspectFile(t, path), false)
			out := filepath.Join(t.TempDir(), "latest.hd5")
			args := []string{"--latest", "-m", "1"}
			if strings.HasPrefix(tc.name, "tup-") && tc.name != "tup-graph" {
				rows := "2"
				if tc.name == "tup-boundary" {
					rows = "128"
				}
				args = append(args, "-l", "/pda/scan:CHUNK="+rows+"x2", "-l", "/pda/channel_1:CHUNK="+rows)
			}
			referenceTool(t, "h5repack", append(args, path, out)...)
			m := inspectFile(t, out)
			doc.Root.compare(t, m, false)
			if tc.name == "tup-pda" && at(t, m, "/pda/scan").Dataset.Index != "single" {
				t.Fatal("single chunk")
			}
			if tc.name == "tup-boundary" && at(t, m, "/pda/scan").Dataset.Index != "fixed-array" {
				t.Fatal("fixed array")
			}
		})
	}
}

func TestInspectBounds(t *testing.T) {
	data, err := os.ReadFile(fixturePath("tis-mrm"))
	if err != nil {
		t.Fatal(err)
	}
	read := func(b []byte, budget uint64) (*Metadata, error) {
		return Inspect(Source{bytes.NewReader(b), uint64(len(b)), 65536}, budget)
	}
	if _, err := read(data, 48); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
	if _, err := read(data[:len(data)-1], 1<<20); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal(err)
	}
	withUserBlock := append(make([]byte, 512), data...)
	if m, err := read(withUserBlock, 1<<20); err != nil || m.Base != 512 {
		t.Fatal(err)
	}
	data[100] ^= 1
	if _, err := read(data, 1<<20); !errors.Is(err, ErrChecksum) {
		t.Fatal(err)
	}
	// Re-sign a malformed continuation pointing back into the same header.
	data[100] ^= 1
	binary.LittleEndian.PutUint64(data[48+27:], 48)
	binary.LittleEndian.PutUint32(data[191:], Checksum(data[48:191]))
	if _, err := read(data, 1<<20); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}

type guardedReader struct{ io.ReaderAt }

func (r guardedReader) ReadAt(p []byte, off int64) (int, error) {
	// /sm/sample_pressure in tup-graph, independently located with h5dump -pH.
	if off < 15756 && off+int64(len(p)) > 15748 {
		return 0, errors.New("read measurement payload")
	}
	return r.ReaderAt.ReadAt(p, off)
}

func TestMetadataSkipsSamples(t *testing.T) {
	b, err := os.ReadFile(fixturePath("tup-graph"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := Inspect(Source{guardedReader{bytes.NewReader(b)}, uint64(len(b)), 65536}, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	ds := at(t, m, "/sm/sample_pressure").Dataset
	if ds.Layout != "contiguous" || ds.Address != 15748 || ds.Size != 8 {
		t.Fatal(ds)
	}
}

func TestLinks(t *testing.T) {
	b, err := os.ReadFile(fixturePath("tup-pda"))
	if err != nil {
		t.Fatal(err)
	}
	// Redirect /pda to the root in the first symbol node. This graph
	// contains a cycle but only one distinct object.
	binary.LittleEndian.PutUint64(b[4176+16:], 5048)
	m, err := Inspect(Source{bytes.NewReader(b), uint64(len(b)), 65536}, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Objects) != 1 || at(t, m, "/pda/pda") != m.Objects[m.Root] {
		t.Fatal("cycle not retained")
	}
	for _, tc := range []struct {
		kind              byte
		payload, external string
	}{
		{1, "/ms", ""}, {64, "\x00other.h5\x00/ms\x00", "other.h5"},
	} {
		wire := append([]byte{1, 8, tc.kind, 1, 'x', byte(len(tc.payload)), 0}, tc.payload...)
		d := decoder{Cursor: Cursor{Path: "/", Data: wire}}
		var o Object
		o.link(&d)
		l := o.Links["x"]
		if d.err != nil || l.Address != Undefined || l.Soft != "/ms" || l.External != tc.external {
			t.Fatal(l, d.err)
		}
	}
}

func FuzzInspect(f *testing.F) {
	// Mutate the first header and re-sign it so fuzzing reaches message
	// decoders rather than stopping at the initial checksum check.
	var corpus [][]byte
	for i, tc := range fixtures {
		b, err := os.ReadFile(fixturePath(tc.name))
		if err != nil {
			f.Fatal(err)
		}
		corpus = append(corpus, b)
		f.Add(uint8(i), uint16(0), []byte{})
		f.Add(uint8(i), uint16(27), []byte{255, 255})
	}
	f.Fuzz(func(t *testing.T, index uint8, pos uint16, change []byte) {
		i := int(index) % len(corpus)
		tc := fixtures[i]
		b := bytes.Clone(corpus[i])
		header := b[tc.root : tc.root+tc.headerSize]
		payload := header[:len(header)-4]
		copy(payload[int(pos)%len(payload):], change)
		binary.LittleEndian.PutUint32(header[len(payload):], Checksum(payload))
		_, _ = Inspect(Source{bytes.NewReader(b), uint64(len(b)), 1 << 18}, 1<<20)
	})
}
