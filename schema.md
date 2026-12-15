# HDF5 validation

`internal/schema` accepts the parsed mapping under TOM's
`representations.hdf5`. The application selects the bound type revision,
parses YAML or JSON and supplies the file. Validation is read-only and
offline. The [SIR example](internal/schema/testdata/sir.json) is the same
schema used in TOM's documentation, serialized as JSON.

An empty mapping checks the superblock and root group. A nonempty mapping
validates the root using JSON Schema Draft 2020-12 with format assertions.
Groups expose child names through `properties` and `patternProperties`.
Use `required` for mandatory children. The five HDF5 keywords are:

| Keyword | Meaning |
| --- | --- |
| `kind` | `group`, `dataset` or `attribute` |
| `dtype` | Physical type, independent of JSON `type`. Supports numeric classes and widths, string length and charset, nested compound fields, enums, arrays and variable-length elements. |
| `shape` | `null` for null space, `[]` for scalar, `[0]` for empty vector. Axes can be fixed, `"*"`, named or offset, e.g. `"N+1"`. |
| `dimensions` | Numeric constraints on named extents. Declared names are inherited until shadowed; implicit names are local to the containing group. |
| `attributes` | Separate schema over the group's or dataset's native attribute names. |

Numerical and string scalars support value constraints. Arrays use metadata
only: `minItems` and `maxItems` check the first extent. Array element checks,
literal array constants and schema references are rejected. Local links
are evaluated at each path; dangling, cyclic and external links cannot
satisfy required names. Errors identify paths such as `/1/intensity/@units`.

The [format limits](compatibility.md#metadata-reader) apply. Validation
limits metadata reads to 64 MiB, path depth to 128, projected objects and
attributes to one million, and scalar dataset strings to 1 MiB. It does not
decode arbitrary array elements or verify payload integrity.

## Provenance and checks

The vocabulary, dimension binding and datatype constraints are adapted
from TOM `0c91956d8250b87ef0b713c1669effa9d7a0ce6d`. The fixture files
`preview.h5` and `schema.h5` come from TOM's CLI and store tests respectively.
`preview.json` and `links.json` serialize the corresponding YAML schemas.
Run `CGO_ENABLED=0 go test ./internal/schema` for adapted TOM tests and
producer checks. The producer checks use focused constraints; they are
not yet complete schemas for file creation.
