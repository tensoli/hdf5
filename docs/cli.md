# hdf5

Run `hdf5 help COMMAND` for flags. Use absolute paths. `--json` switches
structured output from YAML to JSON. Exit codes: 0 success, 1 mismatch,
2 usage or operational failure.

- `dump FILE [PATH] [--depth N] [--limit 10] [--attributes-only]`:
  inline small numeric/string arrays. Attributes use `_` in YAML and `@`
  in JSON. Leading occurrences of the prefix in native names double.
  Datasets with attributes use `value`.
- `tree FILE [PATH] [--depth N] [--attributes] [--fields] [--storage]`:
  display groups, `@attributes`, `.fields`, hard aliases (`=>`) and
  symbolic links (`->`). External targets are never opened.
- `info FILE [PATH] [--recursive]`: file totals or physical object metadata.
- `read FILE PATH [--slice '0:10:2,:'] [--field a,b] [--format csv]`:
  zero-based start:stop:step per axis, excluding stop. Integer indices
  preserve rank. Select attributes with `/@name` or `/dataset/@name`.
  CSV accepts scalars, vectors, matrices and vectors of flat records.
  Use slices for large data: a selection has a 64 MiB read budget and
  a one-million-element presentation limit.
- `version`: report Go and build information.
- `verify FILE`: decode all locally stored datasets and attributes, checking
  checksums where present. Does not follow external links.
- `stats FILE PATH`: finite count, non-finite count (`missing`), minimum,
  maximum, mean and population standard deviation, calculated as float64.
- `diff BEFORE AFTER [--storage] [--values] [--ignore-dimensions]`:
  compare object paths, links, types, shapes and attributes. Storage and
  dataset contents are opt-in. Value comparison requires dimensions.

## Schemas

`schema FILE [--defaults] [--storage] [--generalize]` emits a standalone
[schema](schema.md) after checking it against the source. Native attribute
names go under `attributes.properties`. Defaults capture simple scalars,
not measurements. Storage includes supported chunks, fills and filters.
Hard aliases and symbolic links cannot be represented and cause errors.
Generalization uses independent wildcards; equal lengths do not imply a
relationship. Bind axes explicitly with `--dimension 'N=/time:0,/data:0'`.

`check SCHEMA` compiles a YAML or JSON document. `validate FILE SCHEMA`
validates structure and scalar constraints, not array contents. Use `-`
for a document on stdin.

## Creation

`check SCHEMA --creation` reports unresolved inputs. `create SCHEMA OUTPUT`
resolves required names and paths selected by user inputs, checks the plan,
writes a fresh staging file, validates it, then publishes it. Overwriting
requires `--force`. Use `--dry-run` or `--dry-run --tree` to inspect the
plan without writing. Final file validation runs only on an actual write.

```yaml
# schema.yaml
kind: group
required: [data]
properties:
  data:
    dtype: float32
    shape: [N, C]
    storage: {chunks: [128, C], unlimited: [N]}
    attributes:
      required: [units]
      properties:
        units: {dtype: string, shape: [], default: counts}
```

```sh
hdf5 create schema.yaml empty.h5 --dim N=0 --dim C=3
hdf5 create schema.yaml sample.h5 --set '/data=[[1,2],[3,4]]'
hdf5 schema sample.h5 --storage --defaults | hdf5 create - copy.h5
```

The last command initializes the structure; it does not copy array data.
`--inputs FILE` accepts the following sections, all optional:

```yaml
dimensions:
  B: 128
  /function/1: {N: 0, C: 3}
groups: [/events]
shapes:
  /pressure: [600]
values:
  /@name: Example
  /pressure/@rate: 10
  /function/1/definition: [{ordinal: 1}, {ordinal: 2}, {ordinal: 3}]
files:
  /method: method.yaml
  /channel: {path: traces.bin, shape: [100], offset: 8, stride: 64}
```

Each path must match a concrete property or a single creation pattern in
your schema. Include mandatory attributes unless supplied by `const` or
`default`. Scalar and rectangular YAML values infer dimensions within
the declaring scope. Wildcards are independent. `--dim N=3` supplies a
global fallback; scoped entries override it. Repeat `--group /events`,
`--shape /matrix=3,2`, `--set '/@name=Example'` and `--file /method=FILE`
to select or override entries. Values use YAML syntax; quote numeric
strings inside the argument. Binary files supply packed file-order rows
for fixed datasets. Paths in the document are relative to that document;
flag paths are relative to the working directory. Offset and stride are
bytes. Contiguous vectors infer their length from the remaining bytes.
