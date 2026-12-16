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
- `plot FILE PATH`: draw a [terminal plot](#terminal-plots).
- `table FILE PATH`: display a [terminal table](#terminal-tables).
- `verify FILE`: decode all locally stored datasets and attributes, checking
  checksums where present. Does not follow external links.
- `stats FILE PATH`: finite count, non-finite count (`missing`), minimum,
  maximum, mean and population standard deviation, calculated as float64.
- `diff BEFORE AFTER [--storage] [--values] [--ignore-dimensions]`:
  compare object paths, links, types, shapes and attributes. Storage and
  dataset contents are opt-in. Value comparison requires dimensions.

## Terminal tables

```text
hdf5 table FILE PATH [--field NAME,...] [--slice EXPR] [--limit N | --all]
    [--types] [--width N] [--color auto|always|never] [--ascii]
```

```sh
hdf5 table testdata/tis-mrm.hd5 /ms/function/1/channels/definition --field product_mz,ordinal
hdf5 table testdata/tis-profile.hd5 /ms/events --types
hdf5 table testdata/tup-boundary.hd5 /pda/scan --slice '0:129:2,:' --limit 6
```

Each row represents a compound record, vector element, matrix row or the
same index across a group's equal-length vectors. Use `--field` to select
and order record fields or direct group members. Matrix columns use their
original indices. `--slice` follows `read` syntax and preserves row numbers.

The preview fits the terminal (fallback 80×24), reading the first and last
rows when the selection exceeds the available lines or `--limit`. Zero
restores automatic width or row count. The footer counts selected rows and
fields, including hidden columns. Wide records prioritize text columns;
`--all` disables clipping and shows the complete selection within the read
and presentation limits (64 MiB per read, 1,048,576 cells). Use `--slice`
for larger selections.

`--types` adds a datatype row. RFC 3339 timestamps with a common date and
offset in the displayed rows share a footer label. Empty strings stay blank
and numeric values such as `-1` remain visible. Color defaults to `auto`
as for `plot`. `--ascii` disables color and replaces non-ASCII characters.
Use `read --json` or `read --format csv` for machine-readable values.

## Terminal plots

```text
hdf5 plot FILE PATH [--slice EXPR] [--width N] [--height N]
    [--scale linear|log|sqrt] [--reduce max|mean|min]
    [--color auto|always|never] [--ascii] [--x PATH] [--y PATH]
```

```sh
hdf5 plot testdata/tup-boundary.hd5 /pda/scan
hdf5 plot testdata/tup-boundary.hd5 /pda/scan --slice '0:129:2,0'
hdf5 plot testdata/tis-profile.hd5 /ms/function/1/continuum --slice '1,:'
```

Use `read` slice syntax. One varying dimension draws a bar chart; two draw
a heatmap with columns along x and rows down y. Slice larger arrays first.
Bins group consecutive indices. The first attached dimension scale supplies
tick values, otherwise indices are used. `--x` and `--y` override coordinates
with absolute paths to numeric vectors matching the **unsliced** dimensions.

- A `sample_rate_hz` attribute converts sample indices to elapsed minutes.
  PDA matrices with `wavelength_nm` show time horizontally and wavelength
  vertically. Select a row for a spectrum or a column for a chromatogram.
- TIS `continuum` groups accept `scan,sample` selections. Selected scans
  must share a grid, length and encoding (float32 or uint16). The plot uses
  retention time in seconds and m/z when the axis length matches, otherwise
  sample indices. Select at most 1,048,576 scans at once.

The reader streams bounded blocks, skips non-finite values and reduces each
bin to its maximum by default. `Max` reports the original peak and coordinates
even with `mean` or `min`. The display maps the reduced range to 0–1 before
applying linear, square root or log contrast (`log(1+999x)/log(1000)`).
Nonnegative heatmaps and PDA heatmaps default to log; other plots use linear.

Width and height limit the plot area in terminal cells (0 fits the terminal,
80×24 fallback including labels). Colored heatmaps use two pixels per row.
Auto color uses the fixed Inferno gradient on terminals, adapting to advertised
color depth. Pipes, `TERM=dumb` and `NO_COLOR` disable auto color. `--ascii`
uses plain characters without color. Output is text only.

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
