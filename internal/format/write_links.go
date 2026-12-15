package format

import (
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"path"
	"strings"
	"unicode/utf8"
)

// LinkTarget specifies one local hard target, soft path, or external file
// and path. Hard targets are absolute paths in the concrete creation tree.
type LinkTarget struct {
	Hard, Soft, ExternalFile, ExternalPath string
}

type plannedLink struct {
	body   encoder
	target *Node
}

func (root *Node) concreteNode(p string) *Node {
	if p == "/" {
		return root
	}
	if !path.IsAbs(p) || path.Clean(p) != p {
		return nil
	}
	n := root
	for name := range strings.SplitSeq(p[1:], "/") {
		n = n.Children[name]
		if n == nil {
			return nil
		}
	}
	return n
}

func (root *Node) AddLinks(links map[string]LinkTarget) error {
	for p, l := range links {
		name := path.Base(p)
		parent := root.concreteNode(path.Dir(p))
		if !path.IsAbs(p) || path.Clean(p) != p || !validName(name) || parent == nil || parent.Data != nil || parent.Children[name] != nil {
			return fmt.Errorf("%s: invalid link location: %w", p, ErrInvalid)
		}
		for _, s := range []string{l.Hard, l.Soft, l.ExternalFile, l.ExternalPath} {
			if len(s) > math.MaxUint16 || strings.ContainsRune(s, 0) || !utf8.ValidString(s) {
				return fmt.Errorf("%s: invalid target: %w", p, ErrInvalid)
			}
		}
		var target *Node
		var kind byte
		var value []byte
		switch {
		case l.Hard != "" && l.Soft == "" && l.ExternalFile == "" && l.ExternalPath == "":
			target = root.concreteNode(l.Hard)
			if target == nil {
				return fmt.Errorf("%s: missing hard target %q: %w", p, l.Hard, ErrInvalid)
			}
			target.aliases++
		case l.Soft != "" && l.Hard == "" && l.ExternalFile == "" && l.ExternalPath == "":
			kind, value = 1, []byte(l.Soft)
		case l.ExternalFile != "" && l.ExternalPath != "" && l.Hard == "" && l.Soft == "":
			kind, value = 64, []byte("\x00"+l.ExternalFile+"\x00"+l.ExternalPath+"\x00")
		default:
			return fmt.Errorf("%s: expected one link target: %w", p, ErrInvalid)
		}
		body := encoder{1, 25, kind, 1} // explicit type, UTF-8, two-byte name length
		body.u16(uint64(len(name)))
		body = append(body, name...)
		if target != nil {
			body.u64(0)
		} else {
			body.u16(uint64(len(value)))
			body = append(body, value...)
		}
		if len(body) > math.MaxUint16 {
			return ErrLimit
		}
		if parent.links == nil {
			parent.links = make(map[string]plannedLink)
		}
		parent.links[name] = plannedLink{body, target}
	}
	return nil
}

type hardRef struct {
	offset int
	target *Node
}

type pendingHeader struct {
	address          uint64
	header, messages encoder
	refs             []hardRef
}

// A hard link can point to an ancestor or a later sibling. Reserve only
// affected headers and seal them once all target addresses are known.
func (w *writer) resolveLinks() error {
	for _, p := range w.pending {
		for _, ref := range p.refs {
			addr, ok := w.addresses[ref.target]
			if !ok {
				return ErrInvalid
			}
			binary.LittleEndian.PutUint64(p.messages[ref.offset:], addr)
		}
		b := append(p.header, p.messages...).seal()
		if err := w.writeAt(b, p.address); err != nil {
			return err
		}
	}
	return nil
}

func (w *writer) writeAt(b []byte, addr uint64) error {
	n, err := w.dst.WriteAt(b, int64(addr))
	if err == nil && n != len(b) {
		return io.ErrShortWrite
	}
	return err
}
