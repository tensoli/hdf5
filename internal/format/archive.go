package format

import (
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
)

const archiveLimit = 64 << 20

type Archive struct {
	src   Source
	meta  *Metadata
	root  *Node
	nodes map[string]*Node
}

func archiveMetadata(src Source) (*Metadata, error) {
	m, err := Inspect(src, archiveLimit)
	if err != nil {
		return nil, err
	}
	if m.Base != 0 || m.End != src.Size {
		return nil, fmt.Errorf("user block or trailing data: %w", ErrUnsupported)
	}
	if m.commentPath != "" {
		return nil, fmt.Errorf("%s: object comment: %w", m.commentPath, ErrUnsupported)
	}
	sb, err := src.Read("/", 0, 48)
	if err != nil {
		return nil, err
	}
	if sb[11] != 0 || binary.LittleEndian.Uint64(sb[20:]) != Undefined {
		return nil, fmt.Errorf("open writer or superblock extension: %w", ErrUnsupported)
	}
	return m, nil
}

func PlanArchive(src Source) (*Archive, error) {
	src.Limit = archiveLimit
	m, err := archiveMetadata(src)
	if err != nil {
		return nil, err
	}
	a := &Archive{src: src, meta: m, nodes: make(map[string]*Node)}
	keepMax := false
	for addr, o := range m.Objects {
		a.nodes[m.paths[addr]] = &Node{linkOrder: o.LinkOrder, attrOrder: o.AttributeOrder}
		for _, key := range []string{"_NCProperties", "_nc3_strict", "_Netcdf4Dimid", "_Netcdf4Coordinates"} {
			if _, ok := o.Attributes[key]; ok {
				keepMax = true
			}
		}
	}
	a.root = a.nodes["/"]
	links := make(map[string]LinkTarget)
	r := reader{Source: src, Metadata: *m, remaining: archiveLimit, heaps: make(map[uint64]map[uint64][]byte)}
	for addr, o := range m.Objects {
		path := m.paths[addr]
		n := a.nodes[path]
		if o.Links != nil {
			n.Children = make(map[string]*Node)
			for name, l := range o.Links {
				p := strings.TrimSuffix(path, "/") + "/" + name
				switch {
				case l.External != "":
					links[p] = LinkTarget{ExternalFile: l.External, ExternalPath: l.Soft}
				case l.Soft != "":
					links[p] = LinkTarget{Soft: l.Soft}
				case m.paths[l.Address] != p:
					links[p] = LinkTarget{Hard: m.paths[l.Address]}
				default:
					n.Children[name] = a.nodes[p]
				}
			}
		}
		if o.Datatype != nil {
			t := *o.Datatype
			t.Committed = ""
			n.Datatype = &t
		}
		n.Attrs = make(map[string]*Values, len(o.Attributes))
		for key, attr := range o.Attributes {
			if attr.Space.Null || !slices.Equal(attr.Space.Shape, attr.Space.Max) {
				return nil, fmt.Errorf("%s/@%s: attribute dataspace: %w", path, key, ErrUnsupported)
			}
			v, err := r.readAttribute(path, key)
			if err != nil {
				return nil, err
			}
			n.Attrs[key] = v
		}
		if ds := o.Dataset; ds != nil {
			d := &archiveDataset{src: src, meta: m, path: path, ds: ds}
			if err := d.plan(n, keepMax); err != nil {
				return nil, fmt.Errorf("%s: %w", path, err)
			}
		}
	}
	if err := a.root.AddLinks(links); err != nil {
		return nil, err
	}
	return a, nil
}

func (a *Archive) Write(dst io.WriterAt) error {
	_, err := writeFile(dst, a.root, true)
	return err
}

func (a *Archive) CanRetain() bool {
	for _, n := range a.nodes {
		if n.archive == nil {
			continue
		}
		ds := n.archive.ds
		for i, x := range ds.Space.Max {
			if x == Undefined && n.Unlimited&(1<<i) == 0 {
				return false
			}
		}
		for _, f := range ds.Filters {
			if f.ID == 6 {
				return false
			}
		}
	}
	return true
}

func archiveFill(m *Metadata, ds *Dataset) ([]byte, error) {
	f := m.fills[ds]
	if f.disabled {
		return nil, fmt.Errorf("disabled fill: %w", ErrUnsupported)
	}
	if f.value != nil && HasHeap(ds.Type) {
		if (!ds.Type.Variable && ds.Type.Class != "vlen") || len(f.value) != 16 || binary.LittleEndian.Uint32(f.value) != 0 {
			return nil, fmt.Errorf("nonempty heap fill: %w", ErrUnsupported)
		}
		return make([]byte, 16), nil
	}
	return f.value, nil
}

type archiveDataset struct {
	src   Source
	meta  *Metadata
	path  string
	ds    *Dataset
	block []uint64
}

func (d *archiveDataset) plan(n *Node, keepMax bool) error {
	ds := d.ds
	shape := ds.Space.Shape
	n.Data = &Values{Type: ds.Type, Shape: shape}
	n.Null = ds.Space.Null
	if err := CheckType(ds.Type); err != nil {
		return err
	}
	var err error
	n.Fill, err = archiveFill(d.meta, ds)
	if err != nil {
		return err
	}
	if n.Null {
		return nil
	}
	size, err := ByteSize(ds.Type.Size, shape, math.MaxInt)
	if err != nil {
		return err
	}
	n.archive = d
	n.FillOnly = ds.Address == Undefined && ds.Layout != "compact"
	for i, maximum := range ds.Space.Max {
		if maximum != Undefined && maximum != shape[i] {
			return fmt.Errorf("finite maximum: %w", ErrUnsupported)
		}
		if maximum == Undefined && keepMax {
			n.Unlimited |= 1 << i
		}
	}
	for _, f := range ds.Filters {
		switch f.ID {
		case 1, 2, 6:
		case 3:
			n.Fletcher32 = true
		default:
			return fmt.Errorf("filter %d: %w", f.ID, ErrUnsupported)
		}
	}
	d.block = archiveBlock(shape, ds.Type.Size)
	if size == 0 || n.FillOnly {
		if n.Fletcher32 && size == 0 {
			for i, x := range shape {
				if x == 0 && ds.Space.Max[i] == Undefined {
					n.Unlimited |= 1 << i
				}
			}
		}
		if n.Unlimited != 0 || n.Fletcher32 {
			n.Chunks = d.block
		}
		return nil
	}
	if ds.Layout == "chunked" {
		sparse, err := d.sparse()
		if err != nil {
			return err
		}
		if sparse {
			n.Chunks = slices.Clone(ds.Chunks)
			for i, x := range shape {
				n.Chunks[i] = min(x, n.Chunks[i])
			}
		}
	}
	if size >= 4096 && len(shape) > 0 && (ds.Type.Class == "int" || ds.Type.Class == "uint" || ds.Type.Class == "float") {
		ok, err := d.compressible(n)
		if err != nil {
			return err
		}
		if ok {
			level := 4
			n.Deflate = &level
			n.Shuffle = ds.Type.Size > 1
			n.Fletcher32 = true
		}
	}
	if n.Chunks == nil && (n.Unlimited != 0 || n.Fletcher32) {
		n.Chunks = d.block
	}
	if n.Chunks != nil {
		return CheckChunks(n)
	}
	return nil
}

func archiveBlock(shape []uint64, width uint64) []uint64 {
	b := make([]uint64, len(shape))
	left := max(1, (256<<10)/width)
	for i := len(b) - 1; i >= 0; i-- {
		b[i] = max(1, min(left, shape[i]))
		left /= b[i]
	}
	return b
}

func selections(shape, block []uint64, visit func(Selection) error) error {
	if slices.Contains(shape, uint64(0)) {
		return nil
	}
	s := Selection{Start: make([]uint64, len(shape)), Count: make([]uint64, len(shape))}
	for {
		for i, n := range shape {
			s.Count[i] = min(n-s.Start[i], block[i])
		}
		if err := visit(s); err != nil {
			return err
		}
		i := len(shape) - 1
		for ; i >= 0; i-- {
			s.Start[i] += s.Count[i]
			if s.Start[i] < shape[i] {
				break
			}
			s.Start[i] = 0
		}
		if i < 0 {
			return nil
		}
	}
}

func (d *archiveDataset) sparse() (bool, error) {
	ds := d.ds
	size, err := ByteSize(ds.Type.Size, ds.Chunks, archiveLimit)
	if err != nil {
		return false, err
	}
	r := reader{Source: d.src, Metadata: *d.meta, remaining: archiveLimit}
	c := chunkReader{r: &r, path: d.path, ds: ds, size: size}
	count := 0
	err = selections(ds.Space.Shape, ds.Chunks, func(s Selection) error {
		count++
		if count > maxIndexEntries {
			return ErrLimit
		}
		ref, err := c.locate(s.Start)
		if err != nil {
			return err
		}
		if ref.addr == Undefined {
			return io.EOF
		}
		return nil
	})
	if err == io.EOF {
		return true, nil
	}
	return false, err
}

type measureWriter struct{}

func (measureWriter) WriteAt(b []byte, _ int64) (int, error) { return len(b), nil }

func (d *archiveDataset) compressible(n *Node) (bool, error) {
	level := 4
	trial := *n
	trial.Shuffle, trial.Deflate, trial.Fletcher32 = d.ds.Type.Size > 1, &level, true
	w := writer{dst: measureWriter{}}
	var raw uint64
	block := d.block
	if n.Chunks != nil {
		block = n.Chunks
	}
	start := make([]uint64, len(block))
	for sample := range 3 {
		for i, x := range d.ds.Space.Shape {
			start[i] = (x - block[i]) * uint64(sample) / 2
		}
		v, err := d.meta.Read(d.src, d.path, &Selection{Start: start, Count: block}, archiveLimit*2)
		if err != nil {
			return false, err
		}
		raw += uint64(len(v.Raw))
		idx := trial.chunkIndex(len(v.Raw))
		if err = w.storeChunk(&trial, &idx, v.Raw); err != nil {
			return false, err
		}
		if slices.Equal(block, d.ds.Space.Shape) {
			break
		}
	}
	return w.end+128 < raw-raw/20, nil
}
