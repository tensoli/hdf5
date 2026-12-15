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

// Node is a concrete creation plan. A nil Data denotes a group. Raw data
// and fill values are packed in file order. The caller owns the destination.
type Node struct {
	Children           map[string]*Node
	Attrs              map[string]*Values
	Data               *Values
	Null               bool
	Rows               *RowSource
	Chunks             []uint64
	Unlimited, Shuffle bool
	Deflate            *int
	ScaleOffset        *int
	Fill               []byte
}

type encoder []byte

func (e *encoder) u16(n uint64) { *e = binary.LittleEndian.AppendUint16(*e, uint16(n)) }
func (e *encoder) u32(n uint64) { *e = binary.LittleEndian.AppendUint32(*e, uint32(n)) }
func (e *encoder) u64(n uint64) { *e = binary.LittleEndian.AppendUint64(*e, n) }
func (e encoder) seal() []byte  { return binary.LittleEndian.AppendUint32(e, Checksum(e)) }

func (e *encoder) message(id byte, p []byte) error {
	if len(p) > math.MaxUint16 {
		return ErrLimit
	}
	*e = append(*e, id, byte(len(p)), byte(len(p)>>8), 0)
	*e = append(*e, p...)
	return nil
}

type writer struct {
	deflater *zlib.Writer
	level    int
	dst      io.WriterAt
	end      uint64
	streams  map[*Node]*stream
	fixed    map[*Node]uint64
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
	if root == nil || root.Data != nil {
		return 0, ErrInvalid
	}
	w := writer{dst: dst, end: 48}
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
	var msgs encoder
	if node.Data == nil {
		info := encoder{0, 0}
		info.u64(Undefined)
		info.u64(Undefined)
		if err := msgs.message(2, info); err != nil {
			return 0, err
		}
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
			if err := msgs.message(6, link); err != nil {
				return 0, err
			}
		}
	} else {
		if len(node.Children) != 0 {
			return 0, ErrInvalid
		}
		if err := w.dataset(&msgs, node); err != nil {
			return 0, fmt.Errorf("%s: %w", path, err)
		}
	}
	if len(node.Attrs) > 0 {
		// Modern readers use this message to discover compact attributes.
		info := encoder{0, 0}
		info.u64(Undefined)
		info.u64(Undefined)
		if err := msgs.message(21, info); err != nil {
			return 0, err
		}
	}
	for _, name := range slices.Sorted(maps.Keys(node.Attrs)) {
		if err := w.attr(&msgs, name, node.Attrs[name]); err != nil {
			return 0, fmt.Errorf("%s/@%s: %w", strings.TrimSuffix(path, "/"), name, err)
		}
	}
	if len(msgs) > math.MaxUint32 {
		return 0, ErrLimit
	}
	header := encoder("OHDR\x02\x02")
	header.u32(uint64(len(msgs)))
	header = append(header, msgs...)
	addr, err := w.emit(header.seal())
	if err == nil && w.fixed != nil && node.Data != nil && !node.Unlimited {
		w.fixed[node] = addr
	}
	return addr, err
}

func encodeSpace(shape []uint64, unlimited bool) (encoder, error) {
	if len(shape) > 32 {
		return nil, ErrLimit
	}
	if len(shape) == 0 {
		if unlimited {
			return nil, ErrInvalid
		}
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
		if unlimited && i == 0 {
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

func encodeType(t Datatype, depth int) (encoder, error) {
	if depth > 32 || t.Size == 0 || t.Size > math.MaxUint32 || t.BigEndian {
		return nil, ErrUnsupported
	}
	var b encoder
	switch t.Class {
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
		} else if t.Base == nil || t.Base.Class != "uint" || t.Base.Size != 1 {
			return nil, ErrUnsupported
		}
		b.u32(16)
		b = append(b, 0x10, 0, 0, 0, 1, 0, 0, 0, 0, 0, 8, 0)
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
	return b, nil
}

func (w *writer) pack(v *Values) ([]byte, error) {
	n, err := ByteSize(v.Type.Size, v.Shape, math.MaxInt)
	if err != nil {
		return nil, err
	}
	if !v.Type.Variable && v.Type.Class != "vlen" {
		if len(v.Raw) != n {
			return nil, ErrInvalid
		}
		return v.Raw, nil
	}
	if v.Type.Size != 16 || len(v.Variable) != n/16 {
		return nil, ErrInvalid
	}
	var refs encoder
	for values := v.Variable; len(values) > 0; {
		addr := w.end
		heap := encoder("GCOL\x01\x00\x00\x00")
		heap.u64(0)
		for id := 1; len(values) > 0 && id <= 65535 && len(heap) < 1<<20; id++ {
			p := values[0]
			values = values[1:]
			if len(p) > math.MaxUint32 {
				return nil, ErrLimit
			}
			if len(p) == 0 {
				refs = append(refs, make([]byte, 16)...)
				continue
			}
			refs.u32(uint64(len(p)))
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

func (w *writer) attr(msgs *encoder, name string, v *Values) error {
	if !validName(name) || v == nil {
		return ErrInvalid
	}
	t, err := encodeType(v.Type, 0)
	if err != nil {
		return err
	}
	s, err := encodeSpace(v.Shape, false)
	if err != nil {
		return err
	}
	data, err := w.pack(v)
	if err != nil {
		return err
	}
	if len(t)+len(data)+len(s)+len(name)+10 > math.MaxUint16 {
		return ErrLimit
	}
	a := encoder{3, 0}
	a.u16(uint64(len(name) + 1))
	a.u16(uint64(len(t)))
	a.u16(uint64(len(s)))
	a = append(a, 1)
	a = append(a, name...)
	a = append(a, 0)
	a = append(a, t...)
	a = append(a, s...)
	return msgs.message(12, append(a, data...))
}
