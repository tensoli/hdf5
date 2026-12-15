package format

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"reflect"
	"slices"
	"strings"
)

// A stream retains completed chunk references and at most one partial
// chunk. A flush stores a padded copy of the tail without committing it
// to the completed chunk list.
type stream struct {
	index chunkIndex
	tail  []byte
}

type Recording struct {
	w             writer
	file          *os.File
	root          *Node
	paths         map[string]*Node
	dirty, closed bool
	failed        error
}

// Begin takes ownership of the plan but not the file. Access to the
// recording and its file must be serialized by the caller.
func Begin(file *os.File, root *Node) (*Recording, error) {
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() != 0 || root == nil || root.Data != nil {
		return nil, ErrInvalid
	}
	rec := &Recording{
		w:    writer{dst: file, end: 48, streams: make(map[*Node]*stream), fixed: make(map[*Node]uint64)},
		file: file, root: root, paths: make(map[string]*Node), dirty: true,
	}
	if err := rec.prepare("/", root, 0); err != nil {
		return nil, err
	}
	if err := rec.Flush(); err != nil {
		return nil, err
	}
	return rec, nil
}

func (rec *Recording) prepare(path string, node *Node, depth int) error {
	if node == nil || depth > 128 {
		return ErrInvalid
	}
	// Recording writes fresh object headers at each flush. A stored address
	// could otherwise refer to an obsolete snapshot.
	if node.Data != nil && HasReferences(node.Data.Type) {
		return fmt.Errorf("%s: references require Create: %w", path, ErrUnsupported)
	}
	for name, v := range node.Attrs {
		if v == nil {
			return ErrInvalid
		}
		if HasReferences(v.Type) {
			return fmt.Errorf("%s/@%s: references require Create: %w", strings.TrimSuffix(path, "/"), name, ErrUnsupported)
		}
	}
	for name, child := range node.Children {
		if err := rec.prepare(strings.TrimSuffix(path, "/")+"/"+name, child, depth+1); err != nil {
			return err
		}
	}
	if !node.Unlimited {
		return nil
	}
	v := node.Data
	if v == nil || len(v.Shape) == 0 || len(node.Chunks) != len(v.Shape) || node.Chunks[0] == 0 ||
		!slices.Equal(v.Shape[1:], node.Chunks[1:]) || node.Deflate != nil && (*node.Deflate < 0 || *node.Deflate > 9) {
		return ErrInvalid
	}
	if v.Type.Class != "vlen" && !v.Type.Variable && HasHeap(v.Type) {
		return ErrUnsupported
	}
	size, err := ByteSize(v.Type.Size, node.Chunks, 64<<20)
	if err != nil {
		return err
	}
	if size == 0 || node.Chunks[0] > math.MaxUint32 || v.Shape[0] > maxDirectChunks*node.Chunks[0] {
		return ErrLimit
	}
	st := &stream{index: chunkIndex{size: size, unlimited: true, filtered: node.Shuffle || node.Deflate != nil || node.ScaleOffset != nil}}
	rec.w.streams[node] = st
	rec.paths[path] = node
	if node.FillOnly {
		// Preserve slots preceding future appends and the initialized
		// prefix of a partially filled final chunk.
		st.index.entries = make([]chunkRef, v.Shape[0]/node.Chunks[0])
		for i := range st.index.entries {
			st.index.entries[i].addr = Undefined
		}
		st.tail = make([]byte, int(v.Shape[0]%node.Chunks[0])*(size/int(node.Chunks[0])))
		repeatFill(st.tail, node.Fill)
		node.FillOnly = false
		return nil
	}
	b, err := rec.w.pack(v)
	if err != nil {
		return err
	}
	if err = rec.consume(node, b); err != nil {
		return err
	}
	// Do not retain an initial batch or mutate caller-owned shape slices.
	node.Data = &Values{Type: v.Type, Shape: slices.Clone(v.Shape)}
	return nil
}

func (rec *Recording) consume(node *Node, b []byte) error {
	st := rec.w.streams[node]
	for len(b) > 0 {
		n := min(len(b), st.index.size-len(st.tail))
		st.tail = append(st.tail, b[:n]...)
		b = b[n:]
		if len(st.tail) == st.index.size {
			if err := rec.w.storeChunk(node, &st.index, st.tail); err != nil {
				return err
			}
			st.tail = st.tail[:0]
		}
	}
	return nil
}

func (rec *Recording) status() error {
	if rec.failed != nil {
		return rec.failed
	}
	if rec.closed {
		return os.ErrClosed
	}
	return nil
}

// Attach installs a prevalidated subtree. Any failure while materializing
// initial chunks is terminal, just as it is during Append.
func (rec *Recording) Attach(parent *Node, name, path string, child *Node) error {
	if err := rec.status(); err != nil {
		return err
	}
	if parent.Data != nil || parent.Children[name] != nil || !validName(name) {
		return ErrInvalid
	}
	if err := rec.prepare(path, child, strings.Count(path, "/")); err != nil {
		rec.failed = err
		return err
	}
	parent.Children[name] = child
	if parent.linkOrder != nil {
		parent.linkOrder = append(parent.linkOrder, name)
	}
	rec.dirty = true
	return nil
}

func (rec *Recording) SetAttributes(n *Node, attrs map[string]*Values) error {
	if err := rec.status(); err != nil {
		return err
	}
	if len(attrs) == 0 {
		return ErrInvalid
	}
	for name, v := range attrs {
		if !validName(name) || v == nil {
			return ErrInvalid
		}
		if HasReferences(v.Type) {
			return ErrUnsupported
		}
	}
	if n.attrOrder != nil {
		var added []string
		for name := range attrs {
			if n.Attrs[name] == nil {
				added = append(added, name)
			}
		}
		if len(added) > math.MaxUint16-len(n.attrOrder) {
			return ErrLimit
		}
		slices.Sort(added)
		n.attrOrder = append(n.attrOrder, added...)
	}
	delete(rec.w.fixed, n)
	if n.Attrs == nil {
		n.Attrs = make(map[string]*Values)
	}
	maps.Copy(n.Attrs, attrs)
	rec.dirty = true
	return nil
}

// Append preflights every participating stream before any file or buffer
// changes. Validation errors are retryable; ambiguous write errors are not.
func (rec *Recording) Append(batch map[string]*Values) error {
	if err := rec.status(); err != nil {
		return err
	}
	if len(batch) == 0 {
		return ErrInvalid
	}
	paths := slices.Sorted(maps.Keys(batch))
	for _, path := range paths {
		node, v := rec.paths[path], batch[path]
		if node == nil || v == nil || len(v.Shape) == 0 || v.Shape[0] == 0 ||
			!slices.Equal(node.Data.Shape[1:], v.Shape[1:]) || !reflect.DeepEqual(node.Data.Type, v.Type) {
			return fmt.Errorf("%s: inconsistent batch: %w", path, ErrInvalid)
		}
		if v.Shape[0] > maxDirectChunks*node.Chunks[0]-node.Data.Shape[0] {
			return fmt.Errorf("%s: %w", path, ErrLimit)
		}
		if err := CheckValues(v, 64<<20); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	}
	for _, path := range paths {
		node := rec.paths[path]
		b, err := rec.w.packChecked(batch[path])
		if err == nil {
			err = rec.consume(node, b)
		}
		if err != nil {
			rec.failed = fmt.Errorf("%s: %w", path, err)
			return rec.failed
		}
		node.Data.Shape[0] += batch[path].Shape[0]
	}
	rec.dirty = true
	return nil
}

// Flush appends a fresh metadata snapshot and syncs its blocks before
// replacing the superblock. The superblock overwrite is not crash-atomic.
func (rec *Recording) Flush() error {
	if err := rec.status(); err != nil {
		return err
	}
	if !rec.dirty {
		return nil
	}
	addr, err := rec.w.object("/", rec.root, 0)
	if err == nil {
		err = rec.file.Sync()
	}
	if err == nil {
		_, err = rec.w.finish(addr)
	}
	if err == nil {
		err = rec.file.Sync()
	}
	if err != nil {
		rec.failed = err
		return err
	}
	rec.dirty = false
	return nil
}

// Finish leaves the caller's file open for final validation or publication.
func (rec *Recording) Finish() error {
	if rec.closed {
		return errors.Join(os.ErrClosed, rec.failed)
	}
	err := rec.Flush()
	rec.closed = true
	return err
}
