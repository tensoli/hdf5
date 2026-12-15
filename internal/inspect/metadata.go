package inspect

import (
	"fmt"
	"github.com/tensoli/hdf5/internal/format"
)

func Type(t format.Datatype) any {
	if t.Committed != "" {
		return Map{"committed": t.Committed}
	}
	m := Map{"type": t.Class}
	switch t.Class {
	case "string":
		m["charset"] = "ascii"
		if t.UTF8 {
			m["charset"] = "utf8"
		}
		m["length"] = t.Size
		if t.Variable {
			m["length"] = "variable"
		}
	case "compound":
		fields := Map{}
		for _, field := range t.Fields {
			fields[field.Name] = Type(field.Type)
		}
		m["fields"] = fields
		m["additionalFields"] = false
	case "enum", "array", "vlen":
		m["base"] = Type(*t.Base)
		if t.Class == "array" {
			m["shape"] = t.Shape
		}
		if t.Class == "enum" {
			members := Map{}
			for k, x := range t.Members {
				members[k] = x
				if t.Base.Class == "int" {
					shift := 64 - 8*t.Base.Size
					members[k] = int64(x<<shift) >> shift
				}
			}
			m["members"] = members
		}
	case "opaque":
		m["size"] = t.Size
		m["tag"] = t.Tag
	default:
		return Label(t)
	}
	return m
}

func Storage(ds *format.Dataset) Map {
	m := Map{"layout": ds.Layout}
	if len(ds.Chunks) > 0 {
		m["chunks"] = ds.Chunks
	}
	for _, filter := range ds.Filters {
		switch filter.ID {
		case 1:
			if len(filter.Parameters) > 0 {
				m["deflate"] = filter.Parameters[0]
				continue
			}
		case 2:
			m["shuffle"] = true
			continue
		case 3:
			m["fletcher32"] = true
			continue
		case 6:
			if len(filter.Parameters) > 1 && filter.Parameters[0] == 0 {
				m["scale_offset"] = filter.Parameters[1]
				continue
			}
		}
		m[fmt.Sprintf("filter_%d", filter.ID)] = filter.Parameters
	}
	return m
}
func Space(s format.Dataspace) any {
	if s.Null {
		return nil
	}
	return append([]uint64{}, s.Shape...)
}
func Describe(o *format.Object) Map {
	m := Map{"kind": "group"}
	if t := o.Datatype; t != nil {
		dt := *t
		dt.Committed = ""
		m["kind"] = "datatype"
		m["dtype"] = Type(dt)
	}
	if ds := o.Dataset; ds != nil {
		m["kind"] = "dataset"
		m["dtype"] = Type(ds.Type)
		m["shape"] = Space(ds.Space)
		m["storage"] = Storage(ds)
		m["byte_order"] = "little"
		if ds.Type.BigEndian {
			m["byte_order"] = "big"
		}
		mx := []any{}
		for _, n := range ds.Space.Max {
			if n == format.Undefined {
				mx = append(mx, "unlimited")
			} else {
				mx = append(mx, n)
			}
		}
		m["max_shape"] = mx
		if !ds.Space.Null {
			if n, e := format.ByteSize(1, ds.Space.Shape, ^uint64(0)); e == nil {
				m["elements"] = n
			}
		}
	}
	return m
}
