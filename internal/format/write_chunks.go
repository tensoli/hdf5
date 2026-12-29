package format

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"fmt"
	"math"
	"math/bits"
	"slices"
)

func (w *writer) dataset(msgs *messages, node *Node) error {
	v := node.Data
	t, err := w.typeMessage(v.Type)
	if err != nil {
		return err
	}
	if HasReferences(v.Type) && (node.Rows != nil || node.Fill != nil && v.Type.Class != "vlen") {
		return ErrUnsupported
	}
	s, err := encodeSpace(v.Shape, node.Unlimited)
	if node.Null {
		if len(v.Shape) != 0 || node.Unlimited != 0 || len(node.Chunks) != 0 || node.Rows != nil {
			return ErrInvalid
		}
		s = encoder{2, 0, 0, 2}
	}
	if err != nil {
		return err
	}
	if err := msgs.message(1, s); err != nil {
		return err
	}
	var flags byte
	if v.Type.Committed != "" {
		flags = 3
	}
	if err := msgs.flagged(3, flags, t); err != nil {
		return err
	}
	chunked := len(node.Chunks) > 0
	fill := encoder{3, 10} // late allocation, fill if set
	if chunked {
		fill[1] = 11
	}
	if node.Fill != nil {
		element := node.Fill
		if uint64(len(element)) != v.Type.Size || HasHeap(v.Type) && !allFill(element, nil) {
			return ErrInvalid
		}
		if v.Type.Variable {
			// An empty string has a zero-length heap object. A zeroed
			// descriptor instead denotes a null string in native HDF5.
			element, err = w.emptyStrings(1)
			if err != nil {
				return err
			}
		}
		fill[1] |= 32
		fill.u32(v.Type.Size)
		fill = append(fill, element...)
	}
	if err := msgs.message(5, fill); err != nil {
		return err
	}
	var data []byte
	stream := w.streams[node]
	if stream == nil && node.Rows == nil && node.archive == nil && !node.Null && !node.FillOnly {
		data, err = w.pack(v)
		if err != nil {
			return err
		}
	}
	if !chunked {
		if node.Unlimited != 0 || node.filtered() {
			return ErrInvalid
		}
		addr := uint64(Undefined)
		length := uint64(len(data))
		if node.FillOnly {
			n, err := ByteSize(v.Type.Size, v.Shape, math.MaxInt)
			if err != nil {
				return err
			}
			length = uint64(n)
		} else if node.archive != nil {
			addr, length, err = w.archiveContiguous(node)
			if err != nil {
				return err
			}
		} else if node.Rows != nil {
			addr = w.end
			err = node.Rows.copyRows(node, 0, func(b []byte) error { _, e := w.emit(b); return e })
			if err != nil {
				return err
			}
			length = w.end - addr
			if length == 0 {
				addr = Undefined
			}
		} else if len(data) > 0 && !allFill(data, node.Fill) {
			if err := w.materializeFill(node, data); err != nil {
				return err
			}
			addr, err = w.emit(data)
			if err != nil {
				return err
			}
		}
		layout := encoder{4, 1}
		layout.u64(addr)
		layout.u64(length)
		return msgs.message(8, layout)
	}
	grid, err := gridFor(node, stream != nil)
	if err != nil {
		return err
	}
	size := grid.tileBytes
	pipeline := encoder{2, 0}
	if d := node.ScaleOffset; d != nil {
		if *d < 0 || *d > 15 || v.Type.Class != "float" || v.Type.Size != 8 || v.Type.BigEndian || node.Fill != nil {
			return ErrUnsupported
		}
		pipeline[1]++
		pipeline = append(pipeline, 6, 0, 1, 0, 20, 0)
		// H5Z_SO_FLOAT_DSCALE, IEEE little-endian double, default zero fill.
		for _, n := range [20]uint64{0, uint64(*d), uint64(size / 8), 1, 8, 0, 0, 1} {
			pipeline.u32(n)
		}
	}
	if node.Shuffle {
		pipeline[1]++
		pipeline = append(pipeline, 2, 0, 1, 0, 1, 0)
		pipeline.u32(v.Type.Size)
	}
	if node.Deflate != nil {
		if *node.Deflate < 0 || *node.Deflate > 9 {
			return ErrInvalid
		}
		pipeline[1]++
		pipeline = append(pipeline, 1, 0, 1, 0, 1, 0)
		pipeline.u32(uint64(*node.Deflate))
	}
	if node.Fletcher32 {
		pipeline[1]++
		pipeline = append(pipeline, 3, 0, 0, 0, 0, 0)
	}
	if pipeline[1] > 0 {
		if err := msgs.message(11, pipeline); err != nil {
			return err
		}
	}
	index := node.chunkIndex(size)
	if stream != nil {
		index = stream.index
		data = stream.tail
	}
	if node.archive != nil && !node.FillOnly {
		err = w.archiveChunks(node, &index)
	} else {
		err = w.storeBands(node, &index, grid, data)
	}
	if err != nil {
		return err
	}
	layout, err := w.layout(node, index)
	if err != nil {
		return err
	}
	return msgs.message(8, layout)
}

// Leave logical empty descriptors zero until sparse omission is decided.
// In a mixed tile, give each stored empty string its own heap object.
func (w *writer) materializeFill(node *Node, data []byte) error {
	if !node.Data.Type.Variable || node.Fill == nil {
		return nil
	}
	const batch = 4096 * 16
	for len(data) > 0 {
		part := data[:min(batch, len(data))]
		data = data[len(part):]
		n := 0
		for i := 0; i < len(part); i += 16 {
			if binary.LittleEndian.Uint32(part[i:]) == 0 {
				n++
			}
		}
		if n == 0 {
			continue
		}
		refs, err := w.emptyStrings(n)
		if err != nil {
			return err
		}
		for i := 0; i < len(part); i += 16 {
			if binary.LittleEndian.Uint32(part[i:]) == 0 {
				copy(part[i:i+16], refs[:16])
				refs = refs[16:]
			}
		}
	}
	return nil
}

func (w *writer) storeChunk(node *Node, index *chunkIndex, p []byte) error {
	if len(index.entries) >= maxIndexEntries {
		return ErrLimit
	}
	if allFill(p, node.Fill) {
		index.entries = append(index.entries, chunkRef{addr: Undefined})
		return nil
	}
	if err := w.materializeFill(node, p); err != nil {
		return err
	}
	if d := node.ScaleOffset; d != nil {
		var err error
		p, err = packDecimal(p, *d)
		if err != nil {
			return err
		}
	}
	if node.Shuffle {
		dst := make([]byte, len(p))
		width := int(node.Data.Type.Size)
		rows := len(p) / width
		for i, b := range p[:rows*width] {
			dst[(i%width)*rows+i/width] = b
		}
		copy(dst[rows*width:], p[rows*width:])
		p = dst
	}
	if node.Deflate != nil {
		var buf bytes.Buffer
		z := w.deflater
		if z == nil || w.level != *node.Deflate {
			var err error
			z, err = zlib.NewWriterLevel(&buf, *node.Deflate)
			if err != nil {
				return err
			}
			w.deflater, w.level = z, *node.Deflate
		} else {
			z.Reset(&buf)
		}
		if _, err := z.Write(p); err != nil {
			return err
		}
		if err := z.Close(); err != nil {
			return err
		}
		p = buf.Bytes()
	}
	addr, err := w.emit(p)
	if err != nil {
		return err
	}
	if node.Fletcher32 {
		// A tile may alias the next row in the caller's buffer. Write the
		// trailer separately rather than appending into spare capacity.
		var trailer [4]byte
		binary.LittleEndian.PutUint32(trailer[:], fletcher32(p))
		if _, err = w.emit(trailer[:]); err != nil {
			return err
		}
	}
	index.entries = append(index.entries, chunkRef{addr, w.end - addr, 0})
	return nil
}

// Check the entire input before accepting a batch, even if a partial
// band won't be packed until the next flush.
func decimalRange(p []byte, precision int) (float64, float64, error) {
	if precision < 0 || precision > 15 || len(p)%8 != 0 {
		return 0, 0, ErrInvalid
	}
	quantum := math.Pow10(-precision)
	lo, hi := math.Inf(1), math.Inf(-1)
	for i := 0; i < len(p); i += 8 {
		x := math.Float64frombits(binary.LittleEndian.Uint64(p[i:]))
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return 0, 0, fmt.Errorf("nonfinite scale-offset value: %w", ErrInvalid)
		}
		if math.Abs(x) < quantum {
			continue
		}
		lo = min(lo, x)
		hi = max(hi, x)
	}
	if math.IsInf(lo, 1) {
		lo, hi = 0, 0
	}
	return lo, hi, nil
}

// packDecimal mirrors HDF5's decimal scaling. Values within one quantum
// of zero use the reserved fill code. Deltas are packed most significant
// bit first; a 64-bit width signals an unmodified payload.
func packDecimal(p []byte, precision int) ([]byte, error) {
	lo, hi, err := decimalRange(p, precision)
	if err != nil {
		return nil, err
	}
	scale, quantum := math.Pow10(precision), math.Pow10(-precision)
	base := lo * scale
	span := math.Round(hi*scale - base)
	head := make([]byte, 21, 21+len(p)+1)
	head[4] = 8
	binary.LittleEndian.PutUint64(head[5:], math.Float64bits(lo))
	if math.IsNaN(span) || span >= 1<<63 {
		head[0] = 64
		return append(head, p...), nil
	}
	width := bits.Len64(uint64(span) + 1)
	head[0] = byte(width)
	fill := uint64(1)<<width - 1
	out := head
	var pending byte
	free := 8
	for i := 0; i < len(p); i += 8 {
		x := math.Float64frombits(binary.LittleEndian.Uint64(p[i:]))
		code := fill
		if math.Abs(x) >= quantum {
			code = uint64(math.Round(x*scale - base))
		}
		for left := width; left > 0; {
			n := min(left, free)
			left -= n
			free -= n
			pending |= byte(code>>left&((1<<n)-1)) << free
			if free == 0 {
				out = append(out, pending)
				pending, free = 0, 8
			}
		}
	}
	return append(out, pending), nil
}

// Bound the writer's in-memory references independently of on-disk fanout.
const maxIndexEntries = 1 << 21

type chunkIndex struct {
	size     int
	filtered bool
	entries  []chunkRef
}

func (n *Node) filtered() bool {
	return n.Shuffle || n.Deflate != nil || n.ScaleOffset != nil || n.Fletcher32
}

func (n *Node) chunkIndex(size int) chunkIndex {
	return chunkIndex{size: size, filtered: n.filtered()}
}

func (idx chunkIndex) encoding() (kind, width byte) {
	if !idx.filtered {
		return 0, 8
	}
	// Layout v4 uses one extra byte beyond the uncompressed chunk size.
	return 1, byte(13 + (bits.Len(uint(idx.size))+7)/8)
}

func (idx chunkIndex) records(b encoder, first, n int) (encoder, error) {
	_, width := idx.encoding()
	for i := first; i < first+n; i++ {
		entry := chunkRef{addr: Undefined}
		if i < len(idx.entries) {
			entry = idx.entries[i]
		}
		b.u64(entry.addr)
		if idx.filtered {
			var err error
			b, err = AppendUint(b, int(width)-12, entry.size)
			if err != nil {
				return nil, err
			}
			b.u32(entry.mask)
		}
	}
	return b, nil
}

func (w *writer) layout(node *Node, idx chunkIndex) (encoder, error) {
	// HDF5 2.0.0 requires the smallest common width, including the
	// trailing element size, even when a wider field would fit.
	dims := append(slices.Clone(node.Chunks), node.Data.Type.Size)
	width := (bits.Len64(slices.Max(dims)) + 7) / 8
	layout := encoder{4, 2, 0, byte(len(dims)), byte(width)}
	for _, n := range dims {
		var err error
		layout, err = AppendUint(layout, width, n)
		if err != nil {
			return nil, err
		}
	}
	addr := uint64(Undefined)
	var err error
	allocated := slices.ContainsFunc(idx.entries, func(ref chunkRef) bool { return ref.addr != Undefined })
	switch {
	case bits.OnesCount32(node.Unlimited) > 1:
		layout = append(layout, 5)
		layout.u32(2048)
		layout = append(layout, 100, 40)
		if allocated {
			addr, err = w.chunkTree(node, idx)
		}
	case node.Unlimited != 0:
		layout = append(layout, 4, 32, 4, 4, 16, 10)
		if allocated {
			if node.Unlimited != 1 {
				idx.swizzle(node)
			}
			addr, err = w.extensibleIndex(idx)
		}
	case slices.Equal(node.Data.Shape, node.Chunks):
		layout = append(layout, 1)
		if allocated {
			addr = idx.entries[0].addr
		}
		if idx.filtered && allocated {
			layout[2] = 2
			layout.u64(idx.entries[0].size)
			layout.u32(idx.entries[0].mask)
		}
	default:
		layout = append(layout, 3, 10)
		if allocated {
			addr, err = w.fixedIndex(idx)
		}
	}
	layout.u64(addr)
	return layout, err
}

func (w *writer) fixedIndex(idx chunkIndex) (uint64, error) {
	addr := w.end
	kind, width := idx.encoding()
	h := append(encoder("FAHD\x00"), kind, width, 10)
	h.u64(uint64(len(idx.entries)))
	h.u64(addr + 28)
	if _, err := w.emit(h.seal()); err != nil {
		return 0, err
	}
	b := append(encoder("FADB\x00"), kind)
	b.u64(addr)
	n := len(idx.entries)
	if n <= 1024 {
		return addr, w.writeEntries(idx, b, 0, n)
	}
	bitmap := make([]byte, (n+8191)/8192)
	for first := 0; first < n; first += 1024 {
		if idx.any(first, 1024) {
			setBit(bitmap, uint64(first/1024))
		}
	}
	if _, err := w.emit(append(b, bitmap...).seal()); err != nil {
		return 0, err
	}
	return addr, w.writePages(idx, 0, n)
}

func (idx chunkIndex) any(first, n int) bool {
	if first >= len(idx.entries) {
		return false
	}
	return slices.ContainsFunc(idx.entries[first:min(first+n, len(idx.entries))], func(ref chunkRef) bool { return ref.addr != Undefined })
}

func (w *writer) writeEntries(idx chunkIndex, b encoder, first, n int) error {
	b, err := idx.records(b, first, n)
	if err != nil {
		return err
	}
	_, err = w.emit(b.seal())
	return err
}

func (w *writer) writePages(idx chunkIndex, first, n int) error {
	_, width := idx.encoding()
	for end := first + n; first < end; first += 1024 {
		count := min(1024, end-first)
		if !idx.any(first, count) {
			// Preserve page offsets without materializing an absent page.
			size := uint64(count)*uint64(width) + 4
			if w.end > math.MaxInt64-size {
				return ErrLimit
			}
			w.end += size
			continue
		}
		if err := w.writeEntries(idx, nil, first, count); err != nil {
			return err
		}
	}
	return nil
}

// HDF5 linearizes an extensible array with its unlimited axis first.
func (idx *chunkIndex) swizzle(node *Node) {
	axis := bits.TrailingZeros32(node.Unlimited)
	run := 1
	for i := axis + 1; i < len(node.Chunks); i++ {
		run *= int((node.Data.Shape[i]-1)/node.Chunks[i] + 1)
	}
	span := int((node.Data.Shape[axis]-1)/node.Chunks[axis] + 1)
	out := make([]chunkRef, len(idx.entries))
	for i := 0; i < len(out); i += run {
		dst := (i/run%span)*(len(out)/span) + i/(span*run)*run
		copy(out[dst:], idx.entries[i:i+run])
	}
	idx.entries = out
}

func (w *writer) extensibleIndex(idx chunkIndex) (uint64, error) {
	g := standardEA
	kind, width := idx.encoding()
	addr := w.end
	reserved := 72 + 18 + 4*uint64(width) + 8*g.pointers
	if addr > math.MaxInt64-reserved {
		return 0, ErrLimit
	}
	w.end += reserved
	b := append(encoder("EAIB\x00"), kind)
	b.u64(addr)
	b, err := idx.records(b, 0, 4)
	if err != nil {
		return 0, err
	}
	var supers, superBytes, blocks, blockBytes, direct uint64
	realized := uint64(4)
	for row := uint64(0); row < g.directRows+g.pointers-g.directPointers; row++ {
		first, count, n := g.row(row)
		var pointers encoder
		var bitmap []byte
		pages := n / g.page
		indirect := row >= g.directRows
		if indirect {
			if !idx.any(int(first), int(count*n)) {
				b.u64(Undefined)
				continue
			}
			if pages > 1 {
				bitmap = make([]byte, count*((pages+7)/8))
			}
		}
		for j := uint64(0); j < count; j++ {
			start := first + j*n
			offset := start - 4
			if !indirect {
				offset = first - 4 + direct*n
				direct++
			}
			if !idx.any(int(start), int(n)) {
				pointers.u64(Undefined)
				continue
			}
			at := w.end
			pointers.u64(at)
			block := append(encoder("EADB\x00"), kind)
			block.u64(addr)
			block.u32(offset)
			if pages <= 1 {
				err = w.writeEntries(idx, block, int(start), int(n))
			} else {
				for page := range pages {
					if idx.any(int(start+page*g.page), int(g.page)) {
						setBit(bitmap, j*pages+page)
					}
				}
				if _, err = w.emit(block.seal()); err == nil {
					err = w.writePages(idx, int(start), int(n))
				}
			}
			if err != nil {
				return 0, err
			}
			blocks++
			blockBytes += w.end - at
			realized += n
		}
		if !indirect {
			b = append(b, pointers...)
			continue
		}
		super := append(encoder("EASB\x00"), kind)
		super.u64(addr)
		super.u32(first - 4)
		super = append(super, bitmap...)
		super = append(super, pointers...).seal()
		b.u64(w.end)
		if _, err = w.emit(super); err != nil {
			return 0, err
		}
		supers++
		superBytes += uint64(len(super))
	}
	h := append(encoder("EAHD\x00"), kind, width, 32, 4, 16, 4, 10)
	for _, v := range []uint64{supers, superBytes, blocks, blockBytes, uint64(len(idx.entries)), realized, addr + 72} {
		h.u64(v)
	}
	return addr, w.writeAt(append(h.seal(), b.seal()...), addr)
}
