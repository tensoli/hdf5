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
	t, err := encodeType(v.Type, 0)
	if err != nil {
		return err
	}
	if (node.Rows != nil || node.Fill != nil) && HasReferences(v.Type) {
		return ErrUnsupported
	}
	s, err := encodeSpace(v.Shape, node.Unlimited)
	if node.Null {
		if len(v.Shape) != 0 || node.Unlimited || len(node.Chunks) != 0 || node.Rows != nil {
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
	if err := msgs.message(3, t); err != nil {
		return err
	}
	chunked := len(node.Chunks) > 0
	fill := encoder{3, 10} // late allocation, fill if set
	if chunked {
		fill[1] = 11
	}
	if node.Fill != nil {
		if uint64(len(node.Fill)) != v.Type.Size || v.Type.Variable || v.Type.Class == "vlen" {
			return ErrInvalid
		}
		fill[1] |= 32
		fill.u32(v.Type.Size)
		fill = append(fill, node.Fill...)
	}
	if err := msgs.message(5, fill); err != nil {
		return err
	}
	var data []byte
	stream := w.streams[node]
	if stream == nil && node.Rows == nil && !node.Null && !node.FillOnly {
		data, err = w.pack(v)
		if err != nil {
			return err
		}
	}
	if !chunked {
		if node.Unlimited || node.Shuffle || node.Deflate != nil || node.ScaleOffset != nil {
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
	if len(node.Chunks) != len(v.Shape) {
		return ErrInvalid
	}
	for i, n := range node.Chunks {
		if n == 0 || n > math.MaxUint32 || n > v.Shape[i] && !(i == 0 && node.Unlimited) {
			return ErrInvalid
		}
		if i > 0 && n != v.Shape[i] {
			return ErrUnsupported
		}
	}
	size, err := ByteSize(v.Type.Size, node.Chunks, 64<<20)
	if err != nil {
		return err
	}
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
	if pipeline[1] > 0 {
		if err := msgs.message(11, pipeline); err != nil {
			return err
		}
	}
	index := chunkIndex{size: size, filtered: pipeline[1] > 0, unlimited: node.Unlimited}
	if node.Rows != nil {
		if (v.Shape[0]-1)/node.Chunks[0] >= 1<<20 {
			return ErrLimit
		}
		if err := node.Rows.copyRows(node, size, func(b []byte) error { return w.storeChunk(node, &index, b) }); err != nil {
			return err
		}
	}
	if stream != nil {
		index = stream.index
		data = stream.tail
	}
	for len(data) > 0 {
		n := min(size, len(data))
		p := data[:n:n]
		data = data[n:]
		if n < size {
			padded := make([]byte, size)
			copy(padded, p)
			repeatFill(padded[n:], node.Fill)
			p = padded
		}
		if err := w.storeChunk(node, &index, p); err != nil {
			return err
		}
	}
	layout, err := w.layout(node, index)
	if err != nil {
		return err
	}
	return msgs.message(8, layout)
}

func (w *writer) storeChunk(node *Node, index *chunkIndex, p []byte) error {
	if len(index.entries) >= 1<<20 || index.unlimited && len(index.entries) >= maxDirectChunks {
		return ErrLimit
	}
	if allFill(p, node.Fill) {
		index.entries = append(index.entries, chunkRef{addr: Undefined})
		return nil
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
	index.entries = append(index.entries, chunkRef{addr, uint64(len(p)), 0})
	return nil
}

// packDecimal mirrors HDF5's decimal scaling. Values within one quantum
// of zero use the reserved fill code. Deltas are packed most significant
// bit first; a 64-bit width signals an unmodified payload.
func packDecimal(p []byte, precision int) ([]byte, error) {
	if precision < 0 || precision > 15 || len(p)%8 != 0 {
		return nil, ErrInvalid
	}
	scale := math.Pow10(precision)
	quantum := math.Pow10(-precision)
	lo, hi := math.Inf(1), math.Inf(-1)
	for i := 0; i < len(p); i += 8 {
		x := math.Float64frombits(binary.LittleEndian.Uint64(p[i:]))
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return nil, fmt.Errorf("nonfinite scale-offset value: %w", ErrInvalid)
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

type chunkIndex struct {
	size                int
	filtered, unlimited bool
	entries             []chunkRef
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
	layout := encoder{4, 2, 0, byte(len(node.Chunks) + 1), 4}
	for _, n := range node.Chunks {
		layout.u32(n)
	}
	layout.u32(node.Data.Type.Size)
	addr := uint64(Undefined)
	var err error
	allocated := slices.ContainsFunc(idx.entries, func(ref chunkRef) bool { return ref.addr != Undefined })
	switch {
	case idx.unlimited:
		layout = append(layout, 4, 32, 4, 32, 64, 11)
		if allocated {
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
		layout = append(layout, 3, idx.pageBits())
		if allocated {
			addr, err = w.fixedIndex(idx)
		}
	}
	layout.u64(addr)
	return layout, err
}

// Keep the fixed index in one checksummed block, including long TUP runs.
func (idx chunkIndex) pageBits() byte {
	if len(idx.entries) == 0 {
		return 10
	}
	return byte(max(10, bits.Len(uint(len(idx.entries)-1))))
}

func (w *writer) fixedIndex(idx chunkIndex) (uint64, error) {
	if idx.pageBits() > 20 {
		return 0, ErrLimit
	}
	addr := w.end
	kind, width := idx.encoding()
	h := append(encoder("FAHD\x00"), kind, width, idx.pageBits())
	h.u64(uint64(len(idx.entries)))
	h.u64(addr + 28)
	if _, err := w.emit(h.seal()); err != nil {
		return 0, err
	}
	b := append(encoder("FADB\x00"), kind)
	b.u64(addr)
	b, err := idx.records(b, 0, len(idx.entries))
	if err != nil {
		return 0, err
	}
	_, err = w.emit(b.seal())
	return addr, err
}

// Ten doubling-table rows: 62 direct pointers and 17 indirect slots.
const maxDirectChunks = 4 + 64*(1<<10-1)

func directBlocks(minSize, rows int) []int {
	var sizes []int
	for row := range rows {
		for range 1 << (row / 2) {
			sizes = append(sizes, minSize<<((row+1)/2))
		}
	}
	return sizes
}

var directSizes = directBlocks(64, 10)
var defaultSizes = directBlocks(16, 4)

func (w *writer) extensibleIndex(idx chunkIndex) (uint64, error) {
	if len(idx.entries) > maxDirectChunks {
		return 0, ErrLimit
	}
	addr := w.end
	kind, width := idx.encoding()
	b := append(encoder("EAIB\x00"), kind)
	b.u64(addr)
	b, err := idx.records(b, 0, 4)
	if err != nil {
		return 0, err
	}
	first := 4
	var blocks []byte
	var count uint64
	for i := range 79 {
		if first >= len(idx.entries) {
			b.u64(Undefined)
			continue
		}
		n := directSizes[i]
		b.u64(addr + 72 + 18 + 4*uint64(width) + 79*8 + uint64(len(blocks)))
		block := append(encoder("EADB\x00"), kind)
		block.u64(addr)
		// HDF5 encodes the data block offset relative to its doubling-table row.
		row := bits.Len(uint((first-4)/64+1)) - 1
		block.u32(uint64((1<<row-1)*64 + i*n))
		block, err = idx.records(block, first, n)
		if err != nil {
			return 0, err
		}
		blocks = append(blocks, block.seal()...)
		first += n
		count++
	}
	h := append(encoder("EAHD\x00"), kind, width, 32, 4, 64, 32, 11)
	for _, v := range []uint64{0, 0, count, uint64(len(blocks)), uint64(len(idx.entries)), uint64(first), addr + 72} {
		h.u64(v)
	}
	if _, err = w.emit(h.seal()); err != nil {
		return 0, err
	}
	if _, err = w.emit(b.seal()); err != nil {
		return 0, err
	}
	_, err = w.emit(blocks)
	return addr, err
}
