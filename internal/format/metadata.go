package format

import (
	"bytes"
	"io"
	"maps"
	"slices"
	"strings"
)

// Metadata retains the hard-link graph by file address. Multiple links
// to the same object (including cycles) never require duplicate decoding.
type Metadata struct {
	Base, End, Root uint64
	Version         byte
	Objects         map[uint64]*Object
	paths           map[uint64]string // first hard-link path in sorted traversal
	fills           map[*Dataset]fillValue
	commentPath     string
}

type Object struct {
	Links      map[string]Link // non-nil for groups
	Attributes map[string]Attribute
	Dataset    *Dataset
	Datatype   *Datatype // non-nil for a named datatype
	// Local names in creation order, nil for untracked collections.
	LinkOrder, AttributeOrder []string
}

type Link struct {
	Address        uint64
	Soft, External string
}

type reader struct {
	Source
	Metadata
	remaining uint64
	heaps     map[uint64]map[uint64][]byte
	pending   []func() error
}

// decoder keeps the first field error. Subsequent operations are inert.
type decoder struct {
	Cursor
	err error
}

func (d *decoder) fail(op string, err error) {
	if d.err == nil {
		d.err = &Error{d.Path, d.Offset, op, err}
	}
}
func (d *decoder) uint(n int) uint64 {
	if d.err != nil {
		return 0
	}
	v, err := d.Uint(n)
	d.err = err
	return v
}
func (d *decoder) take(n uint64) []byte {
	if d.err != nil {
		return nil
	}
	b, err := d.Take(n)
	d.err = err
	return b
}
func (d *decoder) sub(n uint64) decoder {
	pos := d.Offset
	b := d.take(n)
	return decoder{Cursor{d.Path, pos, b}, d.err}
}
func (d *decoder) expect(s string) {
	if !bytes.HasPrefix(d.Data, []byte(s)) {
		d.fail("expected "+s, ErrInvalid)
		return
	}
	d.take(uint64(len(s)))
}
func (d *decoder) checksum() {
	if d.err != nil {
		return
	}
	if d.err = d.VerifyChecksum(); d.err == nil {
		d.Data = d.Data[:len(d.Data)-4]
	}
}

// block uses relative addresses on disk and absolute offsets for diagnostics.
func (r *reader) block(path string, addr, size uint64) decoder {
	d := decoder{Cursor: Cursor{Path: path, Offset: r.Base}}
	if addr > r.Size-r.Base {
		d.fail("block address", io.ErrUnexpectedEOF)
		return d
	}
	d.Offset += addr
	if size > r.remaining {
		d.fail("metadata budget", ErrLimit)
		return d
	}
	r.remaining -= size
	d.Data, d.err = r.Source.Read(path, d.Offset, size)
	return d
}

// Check opens the superblock and root header without traversing children.
// An unrestricted schema still requires an actual, readable root group.
func Check(src Source) error {
	r := reader{Source: src, remaining: 64 << 20, heaps: make(map[uint64]map[uint64][]byte)}
	if err := r.superblock(); err != nil {
		return err
	}
	root := &Object{Attributes: make(map[string]Attribute)}
	if err := r.header("/", r.Root, root); err != nil {
		return err
	}
	if root.Links == nil {
		return &Error{"/", r.Base + r.Root, "root group", ErrInvalid}
	}
	if len(r.pending) != 0 {
		_, err := Inspect(src, r.remaining)
		return err
	}
	return nil
}

// Inspect reads metadata only. Limit on src is per block; budget caps the
// combined bytes read including user-block probes and repeated prefixes.
func Inspect(src Source, budget uint64) (*Metadata, error) {
	r := reader{Source: src, remaining: budget, heaps: make(map[uint64]map[uint64][]byte)}
	if err := r.superblock(); err != nil {
		return nil, err
	}
	r.Objects = make(map[uint64]*Object)
	r.paths = make(map[uint64]string)
	if err := r.visit("/", r.Root, 0); err != nil {
		return nil, err
	}
	if r.Objects[r.Root].Links == nil {
		return nil, &Error{"/", r.Base + r.Root, "root group", ErrInvalid}
	}
	for _, resolve := range r.pending {
		if err := resolve(); err != nil {
			return nil, err
		}
	}
	return &r.Metadata, nil
}

// Shared datatype messages address an object header, not a path. Wait for
// hard-link traversal so forward references and aliases resolve identically.
func (r *reader) sharedType(d *decoder, apply func(Datatype) error) {
	path, off := d.Path, d.Offset
	version, kind := d.uint(1), d.uint(1)
	if (version != 2 && version != 3) || kind != 2 {
		d.fail("shared datatype encoding", ErrUnsupported)
		return
	}
	addr := d.uint(8)
	if d.err != nil {
		return
	}
	r.pending = append(r.pending, func() error {
		o := r.Objects[addr]
		if o == nil || o.Datatype == nil {
			return &Error{path, off, "committed datatype target", ErrInvalid}
		}
		return apply(*o.Datatype)
	})
}

func (r *reader) superblock() error {
	const sig = "\x89HDF\r\n\x1a\n"
	for at := uint64(0); ; at = max(512, at*2) {
		d := r.block("/", at, 8)
		if d.err != nil {
			return d.err
		}
		if string(d.Data) == sig {
			r.Base = at
			break
		}
		if at > r.Size/2 || max(512, at*2) >= r.Size {
			return &Error{"/", 0, "signature", ErrInvalid}
		}
	}
	d := r.block("/", 0, 12)
	d.take(8)
	r.Version = byte(d.uint(1))
	if r.Version != 2 && r.Version != 3 {
		d.fail("superblock version", ErrUnsupported)
	}
	if d.uint(1) != 8 || d.uint(1) != 8 {
		d.fail("offset or length width", ErrUnsupported)
	}
	if d.err != nil {
		return d.err
	}
	d = r.block("/", 0, 48)
	d.checksum()
	d.take(12)
	base := d.uint(8)
	d.uint(8) // superblock extension; no shared message tables supported
	end := d.uint(8)
	r.Root = d.uint(8)
	if d.err != nil {
		return d.err
	}
	if end < base || end-base < 48 || end-base > r.Size-r.Base {
		return &Error{"/", r.Base + 28, "file extent", io.ErrUnexpectedEOF}
	}
	r.End = r.Base + (end - base)
	r.Size = r.End
	return nil
}

func (r *reader) visit(path string, addr uint64, depth int) error {
	if _, ok := r.Objects[addr]; ok {
		return nil
	}
	if depth > 128 || len(path) > 65536 || len(r.Objects) >= 1_000_000 {
		return &Error{path, r.Base, "graph depth or size", ErrLimit}
	}
	// Retained paths can repeat a long common prefix many times.
	if uint64(len(path)) > r.remaining {
		return &Error{path, r.Base, "reference path budget", ErrLimit}
	}
	r.remaining -= uint64(len(path))
	o := &Object{Attributes: make(map[string]Attribute)}
	r.Objects[addr] = o
	r.paths[addr] = path
	if err := r.header(path, addr, o); err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(o.Links)) {
		l := o.Links[name]
		if l.Address == Undefined {
			continue
		}
		if err := r.visit(strings.TrimSuffix(path, "/")+"/"+name, l.Address, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func (r *reader) header(path string, addr uint64, o *Object) error {
	var shared *decoder
	d := r.block(path, addr, 6)
	d.expect("OHDR")
	if d.uint(1) != 2 {
		d.fail("object header version", ErrUnsupported)
	}
	flags := d.uint(1)
	if flags&0xc0 != 0 || flags&12 == 8 {
		d.fail("object header flags", ErrUnsupported)
	}
	if d.err != nil {
		return d.err
	}
	width := 1 << (flags & 3)
	prefix := uint64(6 + width)
	if flags&32 != 0 {
		prefix += 16
	}
	if flags&16 != 0 {
		prefix += 4
	}
	d = r.block(path, addr, prefix)
	d.take(prefix - uint64(width))
	n := d.uint(width)
	if n > r.Size-prefix-4 {
		d.fail("header extent", io.ErrUnexpectedEOF)
	}
	if d.err != nil {
		return d.err
	}
	type chunk struct{ addr, size uint64 }
	chunks := []chunk{{addr, prefix + n + 4}}
	seen := map[uint64]bool{addr: true}
	msgHeader := 4
	var links, attrs creationOrder
	var fill fillValue
	if flags&4 != 0 {
		msgHeader = 6
		attrs.tracked = true
	}
	seenMsg := map[uint64]bool{}
	for i := 0; i < len(chunks); i++ {
		part := chunks[i]
		d = r.block(path, part.addr, part.size)
		d.checksum()
		if i == 0 {
			d.take(prefix)
		} else {
			d.expect("OCHK")
		}
		for d.err == nil && len(d.Data) >= msgHeader {
			id, size, opts := d.uint(1), d.uint(2), d.uint(1)
			var position uint64
			if msgHeader == 6 {
				position = d.uint(2)
			}
			m := d.sub(size)
			if m.err != nil {
				return m.err
			}
			if opts&2 != 0 && id != 3 {
				m.fail("shared object message", ErrUnsupported)
			}
			switch id {
			case 1, 2, 3, 4, 5, 8, 11, 17, 21:
				if seenMsg[id] {
					m.fail("duplicate message", ErrInvalid)
				}
				seenMsg[id] = true
			}
			if m.err != nil {
				return m.err
			}
			switch id {
			case 0, 10, 14, 18, 22: // padding, group properties, times, reference count
			case 13:
				r.commentPath = path
			case 4, 5:
				f := decodeFill(&m, id == 4)
				if id == 5 || !seenMsg[5] {
					fill = f
				}
			case 1, 3, 8, 11:
				if o.Dataset == nil {
					o.Dataset = new(Dataset)
				}
				if id == 3 && opts&2 != 0 {
					shared = &m
				} else {
					o.Dataset.message(&m, id)
				}
			case 2, 21:
				if id == 2 {
					o.group()
					r.linkInfo(&m, o, false, &links)
				} else {
					r.linkInfo(&m, o, true, &attrs)
				}
			case 6:
				name, pos := o.link(&m)
				if pos != Undefined {
					links.add(&m, name, pos, "")
				}
			case 12:
				name := r.attribute(&m, o)
				if attrs.tracked {
					attrs.add(&m, name, position, "")
				}
			case 16:
				a, s := m.uint(8), m.uint(8)
				if seen[a] || s < 8 {
					m.fail("continuation", ErrInvalid)
				}
				if len(chunks) >= 4096 {
					m.fail("continuation count", ErrLimit)
				}
				seen[a] = true
				chunks = append(chunks, chunk{a, s})
			case 17:
				r.symbolTable(&m, o)
			default:
				m.fail("object message", ErrUnsupported)
			}
			if m.err != nil {
				return m.err
			}
		}
		if d.err != nil {
			return d.err
		}
		if len(bytes.Trim(d.Data, "\x00")) != 0 {
			return &Error{path, d.Offset, "message gap", ErrInvalid}
		}
	}
	if (o.Links == nil) == (o.Dataset == nil) {
		return &Error{path, r.Base + addr, "object kind", ErrInvalid}
	}
	if seenMsg[3] && !seenMsg[1] && !seenMsg[8] && !seenMsg[4] && !seenMsg[5] && !seenMsg[11] && shared == nil {
		t := o.Dataset.Type
		o.Datatype = &t
		o.Datatype.Committed = path
		o.Dataset = nil
	}
	if ds := o.Dataset; ds != nil {
		if !seenMsg[1] || !seenMsg[3] || !seenMsg[8] {
			return &Error{path, r.Base + addr, "missing dataset message", ErrInvalid}
		}
		validate := func(t Datatype) error {
			ds.Type = t
			if err := ds.validate(); err != nil {
				return &Error{path, r.Base + addr, "dataset layout", err}
			}
			if fill.value != nil || fill.disabled {
				if fill.value != nil && uint64(len(fill.value)) != ds.Type.Size {
					return &Error{path, r.Base + addr, "fill element size", ErrInvalid}
				}
				if r.fills == nil {
					r.fills = make(map[*Dataset]fillValue)
				}
				r.fills[ds] = fill
			}
			return nil
		}
		if shared != nil {
			r.sharedType(shared, validate)
			if shared.err != nil {
				return shared.err
			}
		} else if err := validate(ds.Type); err != nil {
			return err
		}
	}
	var err error
	o.LinkOrder, err = links.names(path, r.Base+addr, len(o.Links))
	if err != nil {
		return err
	}
	o.AttributeOrder, err = attrs.names(path, r.Base+addr, len(o.Attributes))
	return err
}

// cstring consumes a NUL-terminated string within the current block.
func (d *decoder) cstring() string {
	n := bytes.IndexByte(d.Data, 0)
	if n < 0 {
		d.fail("unterminated string", ErrInvalid)
		return ""
	}
	s := string(d.take(uint64(n)))
	d.take(1)
	return s
}

func (d *decoder) absorb(err error) {
	if d.err == nil {
		d.err = err
	}
}
