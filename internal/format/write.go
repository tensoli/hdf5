package format

import (
	"compress/zlib"
	"encoding/binary"
	"fmt"
	"io"
	"maps"
	"math"
	"math/bits"
	"slices"
	"strings"
	"unicode/utf8"
)

// Node is a concrete creation plan. Groups have neither Data nor Datatype. Raw data
// and fill values are packed in file order. The caller owns the destination.
type Node struct {
	Children             map[string]*Node
	links                map[string]plannedLink
	aliases              uint32
	linkOrder, attrOrder []string
	Attrs                map[string]*Values
	Data                 *Values
	Datatype             *Datatype
	Scales               *DimensionScales
	Null                 bool
	Rows                 *RowSource
	archive              *archiveDataset
	Chunks               []uint64
	Unlimited            uint32 // bit i selects an unlimited axis
	ExpectedRows         uint64
	Shuffle              bool
	Fletcher32           bool
	Deflate              *int
	ScaleOffset          *int
	Fill                 []byte // explicit empty heap fills use a zeroed 16-byte descriptor
	FillOnly             bool   // logical extent without a supplied payload
}

type encoder []byte

func (e *encoder) u16(n uint64) { *e = binary.LittleEndian.AppendUint16(*e, uint16(n)) }
func (e *encoder) u32(n uint64) { *e = binary.LittleEndian.AppendUint32(*e, uint32(n)) }
func (e *encoder) u64(n uint64) { *e = binary.LittleEndian.AppendUint64(*e, n) }
func (e encoder) seal() []byte  { return binary.LittleEndian.AppendUint32(e, Checksum(e)) }

type messages struct {
	encoder
	tracked  bool
	nextAttr uint64
}

func (e *messages) message(id byte, p []byte) error {
	return e.flagged(id, 0, p)
}

func (e *messages) flagged(id, flags byte, p []byte) error {
	if len(p) > math.MaxUint16 {
		return ErrLimit
	}
	e.encoder = append(e.encoder, id, byte(len(p)), byte(len(p)>>8), flags)
	if e.tracked {
		var pos uint64
		if id == 12 {
			pos = e.nextAttr
			e.nextAttr++
		}
		e.u16(pos)
	}
	e.encoder = append(e.encoder, p...)
	return nil
}

type writer struct {
	archiving bool
	root      *Node
	addresses map[*Node]uint64
	typeUses  map[*Node]uint64
	deflater  *zlib.Writer
	level     int
	dst       io.WriterAt
	end       uint64
	streams   map[*Node]*stream
	fixed     map[*Node]uint64
	layouts   map[*Node]encoder
}

func (w *writer) emit(data []byte) (uint64, error) {
	addr := w.end
	if uint64(len(data)) > math.MaxInt64-addr {
		return 0, ErrLimit
	}
	n, err := w.dst.WriteAt(data, int64(addr))
	if err != nil {
		return 0, err
	}
	if n != len(data) {
		return 0, io.ErrShortWrite
	}
	w.end += uint64(n)
	return addr, nil
}

// Write creates a fresh file. Publish the superblock only after every
// referenced block has been written. The destination must be empty.
func Write(dst io.WriterAt, root *Node) (uint64, error) {
	return writeFile(dst, root, false)
}

func writeFile(dst io.WriterAt, root *Node, archiving bool) (uint64, error) {
	if root == nil || root.Data != nil || root.Datatype != nil {
		return 0, ErrInvalid
	}
	w := writer{root: root, dst: dst, end: 48, addresses: make(map[*Node]uint64), typeUses: make(map[*Node]uint64), archiving: archiving}
	if err := w.reserveReferences(root, "/", 0); err != nil {
		return 0, err
	}
	addr, err := w.object("/", root, 0)
	if err != nil {
		return 0, err
	}
	return w.finish(addr)
}

func (w *writer) finish(root uint64) (uint64, error) {
	sb := encoder("\x89HDF\r\n\x1a\n\x03\x08\x08\x00")
	sb.u64(0)
	sb.u64(Undefined)
	sb.u64(w.end)
	sb.u64(root)
	n, err := w.dst.WriteAt(sb.seal(), 0)
	if err != nil {
		return 0, err
	}
	if n != 48 {
		return 0, io.ErrShortWrite
	}
	return w.end, nil
}

func validName(name string) bool {
	return name != "" && name != "." && !strings.ContainsAny(name, "\x00/") && utf8.ValidString(name) && len(name) < math.MaxUint16
}

func (w *writer) object(path string, node *Node, depth int) (uint64, error) {
	if node == nil || depth > 128 || len(path) > 65536 {
		return 0, ErrInvalid
	}
	if addr, ok := w.fixed[node]; ok {
		return addr, nil
	}
	msgs := messages{tracked: node.attrOrder != nil}
	target, reserved := w.addresses[node]
	if uses := uint64(node.aliases) + w.typeUses[node]; uses != 0 {
		if uses >= math.MaxUint32 {
			return 0, ErrLimit
		}
		count := encoder{0}
		count.u32(uses + 1)
		if err := msgs.message(22, count); err != nil {
			return 0, err
		}
	}
	if node.Datatype != nil {
		if node.Data != nil || len(node.Children) != 0 || node.Datatype.Committed != "" {
			return 0, ErrInvalid
		}
		t, err := encodeType(*node.Datatype, 0)
		if err != nil {
			return 0, err
		}
		if err = msgs.flagged(3, 5, t); err != nil {
			return 0, err
		}
	} else if node.Data == nil {
		links := make([]heapObject, 0, len(node.Children)+len(node.links))
		for _, name := range slices.Sorted(maps.Keys(node.Children)) {
			if !validName(name) {
				return 0, fmt.Errorf("%s: invalid link name %q", path, name)
			}
			child, err := w.object(strings.TrimSuffix(path, "/")+"/"+name, node.Children[name], depth+1)
			if err != nil {
				return 0, err
			}
			link := encoder{1, 17, 1} // UTF-8, two-byte name length
			link.u16(uint64(len(name)))
			link = append(link, name...)
			link.u64(child)
			links = append(links, heapObject{name: name, body: link})
		}
		for _, name := range slices.Sorted(maps.Keys(node.links)) {
			link := node.links[name]
			if link.target != nil {
				addr, ok := w.addresses[link.target]
				if !ok {
					return 0, ErrInvalid
				}
				link.body = slices.Clone(link.body)
				binary.LittleEndian.PutUint64(link.body[len(link.body)-8:], addr)
			}
			links = append(links, heapObject{name: name, body: link.body})
		}
		if err := w.collection(&msgs, links, false, node.linkOrder); err != nil {
			return 0, fmt.Errorf("%s: links: %w", path, err)
		}
	} else {
		if len(node.Children) != 0 {
			return 0, ErrInvalid
		}
		if layout, ok := w.layouts[node]; ok {
			msgs.encoder = layout
		} else if err := w.dataset(&msgs, node); err != nil {
			return 0, fmt.Errorf("%s: %w", path, err)
		} else if reserved && w.layouts != nil && node.Unlimited&1 == 0 {
			w.layouts[node] = slices.Clip(msgs.encoder)
		}
	}
	if len(node.Attrs) > 0 || msgs.tracked {
		attrs := make([]heapObject, 0, len(node.Attrs))
		for _, name := range slices.Sorted(maps.Keys(node.Attrs)) {
			body, err := w.attr(name, node.Attrs[name])
			if err != nil {
				return 0, fmt.Errorf("%s/@%s: %w", strings.TrimSuffix(path, "/"), name, err)
			}
			attrs = append(attrs, heapObject{name: name, body: body})
		}
		if err := w.collection(&msgs, attrs, true, node.attrOrder); err != nil {
			return 0, fmt.Errorf("%s: attributes: %w", path, err)
		}
	}
	if len(msgs.encoder) > math.MaxUint32 {
		return 0, ErrLimit
	}
	header := encoder("OHDR\x02\x02")
	if msgs.tracked {
		header[5] |= 12
	}
	if reserved {
		prefix := messages{encoder: header, tracked: msgs.tracked}
		prefix.u32(node.continuationSize())
		var continuation encoder
		continuation.u64(w.end)
		continuation.u64(uint64(len(msgs.encoder)) + 8)
		if err := prefix.message(16, continuation); err != nil {
			return 0, err
		}
		if err := w.writeAt(prefix.seal(), target); err != nil {
			return 0, err
		}
		header = encoder("OCHK")
	} else {
		header.u32(uint64(len(msgs.encoder)))
	}
	addr := w.end
	if reserved {
		addr = target
	}
	header = append(header, msgs.encoder...)
	_, err := w.emit(header.seal())
	if err == nil && !reserved && w.fixed != nil && node.Data != nil && node.Unlimited&1 == 0 {
		w.fixed[node] = addr
	}
	return addr, err
}

func encodeSpace(shape []uint64, unlimited uint32) (encoder, error) {
	if len(shape) > 32 {
		return nil, ErrLimit
	}
	if unlimited>>len(shape) != 0 {
		return nil, ErrInvalid
	}
	if len(shape) == 0 {
		return encoder{2, 0, 0, 0}, nil
	}
	b := encoder{2, byte(len(shape)), 1, 1}
	for _, n := range shape {
		if n == Undefined {
			return nil, ErrInvalid
		}
		b.u64(n)
	}
	for i, n := range shape {
		if unlimited&(1<<i) != 0 {
			n = Undefined
		}
		b.u64(n)
	}
	return b, nil
}

func CheckType(t Datatype) error {
	_, err := encodeType(t, 0)
	return err
}

// The padded tag length must fit in one byte and be a multiple of eight.
const MaxOpaqueTag = 248

func encodeType(t Datatype, depth int) (encoder, error) {
	if t.Tag != "" && t.Class != "opaque" {
		return nil, ErrInvalid
	}
	if depth > 0 && t.Committed != "" {
		return nil, ErrUnsupported
	}
	if depth > 32 || t.Size == 0 || t.Size > math.MaxUint32 || t.Variable && t.Class != "string" {
		return nil, ErrUnsupported
	}
	if t.BigEndian && t.Class != "uint" && t.Class != "int" && t.Class != "float" {
		return nil, ErrUnsupported
	}
	var b encoder
	switch t.Class {
	case "opaque":
		if len(t.Tag) > MaxOpaqueTag || strings.ContainsRune(t.Tag, 0) {
			return nil, ErrInvalid
		}
		n := (len(t.Tag) + 7) &^ 7
		b = encoder{0x15, byte(n), 0, 0}
		b.u32(t.Size)
		b = append(b, t.Tag...)
		b = append(b, make([]byte, n-len(t.Tag))...)
	case "reference":
		if t.Size != 8 {
			return nil, ErrUnsupported
		}
		b = encoder{0x17, 0, 0, 0}
		b.u32(8)
	case "uint", "int":
		if t.Size > 8 || t.Size&(t.Size-1) != 0 {
			return nil, ErrUnsupported
		}
		b = encoder{0x10, 0, 0, 0}
		if t.Class == "int" {
			b[1] = 8
		}
		b.u32(t.Size)
		b.u16(0)
		b.u16(8 * t.Size)
	case "float":
		if t.Size != 4 && t.Size != 8 {
			return nil, ErrUnsupported
		}
		b = encoder{0x11, 0x20, byte(8*t.Size - 1), 0}
		b.u32(t.Size)
		b.u16(0)
		b.u16(8 * t.Size)
		if t.Size == 4 {
			b = append(b, 23, 8, 0, 23)
			b.u32(127)
		} else {
			b = append(b, 52, 11, 0, 52)
			b.u32(1023)
		}
	case "string", "vlen":
		if t.Padding > 2 {
			return nil, ErrInvalid
		}
		if t.Class == "string" && !t.Variable {
			b = encoder{0x13, byte(t.Padding), 0, 0}
			if t.UTF8 {
				b[1] |= 16
			}
			b.u32(t.Size)
			return b, nil
		}
		if t.Size != 16 {
			return nil, ErrInvalid
		}
		b = encoder{0x19, 0, 0, 0}
		if t.Class == "string" {
			b[1] = 1 | byte(t.Padding<<4)
			if t.UTF8 {
				b[2] = 1
			}
		}
		base := Datatype{Class: "uint", Size: 1}
		if t.Class == "vlen" {
			if t.Base == nil {
				return nil, ErrInvalid
			}
			base = *t.Base
		}
		encoded, err := encodeType(base, depth+1)
		if err != nil {
			return nil, err
		}
		b.u32(16)
		b = append(b, encoded...)
	case "array", "enum":
		if t.Base == nil {
			return nil, ErrInvalid
		}
		base, err := encodeType(*t.Base, depth+1)
		if err != nil {
			return nil, err
		}
		if t.Class == "array" {
			n, err := ByteSize(t.Base.Size, t.Shape, t.Size)
			if err != nil || uint64(n) != t.Size || len(t.Shape) == 0 || len(t.Shape) > 32 {
				return nil, ErrInvalid
			}
			b = encoder{0x3a, 0, 0, 0}
			b.u32(t.Size)
			b = append(b, byte(len(t.Shape)))
			for _, dim := range t.Shape {
				b.u32(dim)
			}
			return append(b, base...), nil
		}
		if t.Base.Class != "int" && t.Base.Class != "uint" || t.Size != t.Base.Size || len(t.Members) == 0 || len(t.Members) > math.MaxUint16 {
			return nil, ErrInvalid
		}
		b = encoder{0x38, byte(len(t.Members)), byte(len(t.Members) >> 8), 0}
		b.u32(t.Size)
		b = append(b, base...)
		names := slices.Sorted(maps.Keys(t.Members))
		for _, name := range names {
			if !validName(name) {
				return nil, ErrInvalid
			}
			b = append(b, name...)
			b = append(b, 0)
		}
		seen := make(map[uint64]bool)
		for _, name := range names {
			n := t.Members[name]
			if seen[n] {
				return nil, ErrInvalid
			}
			seen[n] = true
			b, err = AppendUint(b, int(t.Size), n)
			if err != nil {
				return nil, err
			}
			if t.Base.BigEndian {
				slices.Reverse(b[len(b)-int(t.Size):])
			}
		}
	case "compound":
		if len(t.Fields) == 0 || len(t.Fields) > math.MaxUint16 {
			return nil, ErrInvalid
		}
		b = encoder{0x36, byte(len(t.Fields)), byte(len(t.Fields) >> 8), 0}
		b.u32(t.Size)
		seen := map[string]bool{}
		var end uint64
		for _, f := range t.Fields {
			if seen[f.Name] || !validName(f.Name) || f.Offset < end || f.Offset > t.Size || f.Type.Size > t.Size-f.Offset {
				return nil, ErrInvalid
			}
			seen[f.Name] = true
			end = f.Offset + f.Type.Size
			member, err := encodeType(f.Type, depth+1)
			if err != nil {
				return nil, err
			}
			b = append(b, f.Name...)
			b = append(b, 0)
			b, err = AppendUint(b, (bits.Len64(t.Size)+7)/8, f.Offset)
			if err != nil {
				return nil, err
			}
			b = append(b, member...)
		}
	default:
		return nil, ErrUnsupported
	}
	if t.BigEndian {
		b[1] |= 1
	}
	return b, nil
}

func HasHeap(t Datatype) bool {
	if t.Variable || t.Class == "vlen" {
		return true
	}
	if t.Class == "array" && t.Base != nil {
		return HasHeap(*t.Base)
	}
	if t.Class == "compound" {
		for _, f := range t.Fields {
			if HasHeap(f.Type) {
				return true
			}
		}
	}
	return false
}

func (w *writer) pack(v *Values) ([]byte, error) {
	if err := CheckValues(v, math.MaxInt); err != nil {
		return nil, err
	}
	return w.packChecked(v)
}

func (w *writer) packChecked(v *Values) ([]byte, error) {
	if !v.Type.Variable && v.Type.Class != "vlen" {
		return w.packReferences(v)
	}
	values, width := v.Variable, uint64(1)
	if typedSequence(v.Type) {
		// Finish child heaps before assigning addresses in the parent heap.
		width = v.Type.Base.Size
		values = make([][]byte, len(v.Sequences))
		for i := range v.Sequences {
			data, err := w.packChecked(&v.Sequences[i])
			if err != nil {
				return nil, err
			}
			values[i] = data
		}
	}
	return w.packHeap(len(values), width, func(i int) []byte {
		if len(values[i]) == 0 {
			if w.archiving && v.Type.Variable && !allFill(v.Raw[i*16:(i+1)*16], nil) {
				return []byte{}
			}
			return nil
		}
		return values[i]
	})
}

func (w *writer) emptyStrings(n int) (encoder, error) {
	return w.packHeap(n, 1, func(int) []byte { return []byte{} })
}

// A nil element has a null descriptor. A non-nil zero-length element
// gets a real heap object so native readers return "" rather than NULL.
func (w *writer) packHeap(count int, width uint64, value func(int) []byte) (encoder, error) {
	var refs encoder
	for i := 0; i < count; {
		addr := w.end
		heap := encoder("GCOL\x01\x00\x00\x00")
		heap.u64(0)
		for id := 1; i < count && id <= 65535 && len(heap) < 1<<20; id++ {
			p := value(i)
			i++
			if p == nil {
				refs = append(refs, make([]byte, 16)...)
				continue
			}
			refs.u32(uint64(len(p)) / width)
			refs.u64(addr)
			refs.u32(uint64(id))
			heap.u16(uint64(id))
			heap.u16(0)
			heap.u32(0)
			heap.u64(uint64(len(p)))
			heap = append(heap, p...)
			heap = append(heap, make([]byte, (-len(heap))&7)...)
		}
		if len(heap) == 16 {
			continue
		}
		if len(heap) < 4096 {
			free := 4096 - len(heap)
			if free >= 16 {
				heap.u64(0)
				heap.u64(uint64(free))
			}
			heap = append(heap, make([]byte, 4096-len(heap))...)
		}
		binary.LittleEndian.PutUint64(heap[8:], uint64(len(heap)))
		if _, err := w.emit(heap); err != nil {
			return nil, err
		}
	}
	return refs, nil
}

func (w *writer) typeMessage(t Datatype) (encoder, error) {
	if t.Committed == "" {
		return encodeType(t, 0)
	}
	addr, ok := w.addresses[w.root.referenceTarget(t.Committed)]
	if !ok {
		return nil, ErrInvalid
	}
	b := encoder{3, 2}
	b.u64(addr)
	return b, nil
}

func (w *writer) attr(name string, v *Values) (encoder, error) {
	if !validName(name) || v == nil {
		return nil, ErrInvalid
	}
	t, err := w.typeMessage(v.Type)
	if err != nil {
		return nil, err
	}
	s, err := encodeSpace(v.Shape, 0)
	if err != nil {
		return nil, err
	}
	data, err := w.pack(v)
	if err != nil {
		return nil, err
	}
	if len(t) > math.MaxUint16 || len(s) > math.MaxUint16 {
		return nil, ErrLimit
	}
	a := encoder{3, 0}
	if v.Type.Committed != "" {
		a[1] = 1
	}
	a.u16(uint64(len(name) + 1))
	a.u16(uint64(len(t)))
	a.u16(uint64(len(s)))
	a = append(a, 1)
	a = append(a, name...)
	a = append(a, 0)
	a = append(a, t...)
	a = append(a, s...)
	return append(a, data...), nil
}
