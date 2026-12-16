// Package schema implements the HDF5 vocabulary for JSON Schema Draft 2020-12.
package schema

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/tensoli/hdf5/internal/format"

	js "github.com/santhosh-tekuri/jsonschema/v6"
	"golang.org/x/text/message"
)

// Keep physical metadata alongside the logical JSON instance. Attribute
// names never compete with child names, even on datasets with attributes.
type object struct {
	kind        string
	dtype       *datatype
	shape       []uint64
	value       any
	attrs       map[string]*object
	children    map[string]*object
	shapeErrors map[*constraint]error
	checkScales func(string, *format.DimensionScales) error
	lookup      func(string) (*format.Object, error)
}

const attributePath = "\x00" // impossible in a native HDF5 name

func (o *object) project() any {
	if o.kind == "group" {
		values := o.value.(map[string]any)
		o.children = make(map[string]*object, len(values))
		for key, v := range values {
			child := v.(*object)
			o.children[key] = child
			values[key] = child.project()
		}
	}
	return o.value
}

// A compiler belongs to one type revision. The vocabulary callbacks receive
// JSON values and instance paths, so scope the physical root to one validation.
type Schema struct {
	document  map[string]any
	mu        sync.Mutex
	root      *object
	hasScales bool
	schema    *js.Schema
}

type constraint struct {
	owner              *Schema
	kind               string
	dtype              *datatype
	attributes         *js.Schema
	dimensions         map[string]*js.Schema
	shape              []axis
	hasShape           bool
	scales             *format.DimensionScales
	minItems, maxItems *uint64
}

// The draft metaschema does not know that these two additional locations
// hold schemas. Check them before the compiler enqueues their keywords.
var draft = js.NewCompiler().MustCompile("https://json-schema.org/draft/2020-12/schema")

type offlineLoader struct{}

func (offlineLoader) Load(url string) (any, error) {
	return nil, fmt.Errorf("external schema resource %q is not supported", url)
}

func Compile(input map[string]any) (*Schema, error) {
	if len(input) == 0 {
		return &Schema{}, nil
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	doc, err := js.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	if err := checkKeywords(doc); err != nil {
		return nil, err
	}
	compiler := js.NewCompiler()
	compiler.DefaultDraft(js.Draft2020)
	compiler.AssertFormat()
	compiler.UseLoader(offlineLoader{})
	s := &Schema{document: doc.(map[string]any)}
	const loc = "urn:tom:hdf5-schema"
	compiler.RegisterVocabulary(&js.Vocabulary{
		URL:        "urn:tom:hdf5",
		Schema:     &js.Schema{Bool: new(true)},
		Subschemas: []js.SchemaPath{{js.Prop("attributes")}, {js.Prop("dimensions"), js.AllProp{}}},
		Compile:    s.compile,
	})
	compiler.AssertVocabs()
	if err := compiler.AddResource(loc, doc); err != nil {
		return nil, err
	}
	sch, err := compiler.Compile(loc)
	if err != nil {
		return nil, err
	}
	prepareArrays(sch)
	s.schema = sch
	return s, nil
}

// Inspect only schema-bearing positions. Names such as "$ref" may be
// legitimate HDF5 children or members of a literal constant.
func checkKeywords(value any) error {
	m, _ := value.(map[string]any)
	if len(m) == 0 {
		return nil
	}
	if v, ok := m["$schema"]; ok && v != "https://json-schema.org/draft/2020-12/schema" {
		return errors.New("only JSON Schema Draft 2020-12 is supported")
	}
	for _, key := range []string{"$ref", "$dynamicRef", "$recursiveRef"} {
		if _, ok := m[key]; ok {
			return fmt.Errorf("%s is not supported yet", key)
		}
	}
	for _, key := range []string{"properties", "patternProperties", "$defs", "dependentSchemas", "definitions", "dependencies", "dimensions"} {
		children, _ := m[key].(map[string]any)
		for _, v := range children {
			if err := checkKeywords(v); err != nil {
				return err
			}
		}
	}
	for _, key := range []string{"allOf", "anyOf", "oneOf", "prefixItems"} {
		children, _ := m[key].([]any)
		for _, v := range children {
			if err := checkKeywords(v); err != nil {
				return err
			}
		}
	}
	for _, key := range []string{"attributes", "additionalProperties", "unevaluatedProperties", "propertyNames", "items", "unevaluatedItems", "contains", "if", "then", "else", "not", "contentSchema"} {
		if err := checkKeywords(m[key]); err != nil {
			return err
		}
	}
	return nil
}

// Logical arrays are empty markers; enforce size using the first extent in
// the extension instead of applying JSON length checks to the marker.
func prepareArrays(s *js.Schema) {
	if s == nil {
		return
	}
	s.MinItems, s.MaxItems = nil, nil
	for _, sub := range s.Properties {
		prepareArrays(sub)
	}
	for _, sub := range s.PatternProperties {
		prepareArrays(sub)
	}
	for _, sub := range s.DependentSchemas {
		prepareArrays(sub)
	}
	for _, list := range [][]*js.Schema{s.OneOf, s.AnyOf, s.AllOf, {s.If, s.Then, s.Else, s.Not, s.UnevaluatedProperties}} {
		for _, sub := range list {
			prepareArrays(sub)
		}
	}
	if sub, ok := s.AdditionalProperties.(*js.Schema); ok {
		prepareArrays(sub)
	}
	for _, ext := range s.Extensions {
		prepareArrays(ext.(*constraint).attributes)
	}
}

func (s *Schema) compile(ctx *js.CompilerContext, m map[string]any) (js.SchemaExt, error) {
	c := &constraint{owner: s}
	scales, err := parseScales(m)
	if err != nil {
		return nil, err
	}
	if scales != nil {
		c.scales = scales
		s.hasScales = true
	}
	for key, v := range m {
		switch key {
		case "storage":
			if _, err := parseStorage(m); err != nil {
				return nil, err
			}
		case "kind":
			c.kind, _ = v.(string)
			if c.kind != "group" && c.kind != "dataset" && c.kind != "attribute" && c.kind != "datatype" {
				return nil, fmt.Errorf("invalid HDF5 kind %v", v)
			}
		case "dtype":
			d, err := parseType(v)
			if err != nil {
				return nil, err
			}
			c.dtype = d
		case "shape":
			shape, err := parseShape(v)
			if err != nil {
				return nil, err
			}
			c.hasShape, c.shape = true, shape
		case "attributes":
			if _, ok := v.(map[string]any); !ok {
				return nil, errors.New("attributes must be a schema mapping")
			}
			if err := draft.Validate(v); err != nil {
				return nil, fmt.Errorf("attributes: %w", err)
			}
			c.attributes = ctx.Enqueue([]string{"attributes"})
		case "dimensions":
			dims, ok := v.(map[string]any)
			if !ok {
				return nil, errors.New("dimensions must be a mapping")
			}
			c.dimensions = map[string]*js.Schema{}
			for name, val := range dims {
				if _, ok := val.(map[string]any); !ok || !dimensionName.MatchString(name) {
					return nil, fmt.Errorf("invalid dimension declaration %q", name)
				}
				if err := draft.Validate(val); err != nil {
					return nil, fmt.Errorf("dimension %s: %w", name, err)
				}
				c.dimensions[name] = ctx.Enqueue([]string{"dimensions", name})
			}
		case "items", "prefixItems", "additionalItems", "unevaluatedItems", "contains", "minContains", "maxContains", "uniqueItems":
			return nil, fmt.Errorf("%s requires array content validation, unsupported for HDF5", key)
		case "const":
			if _, ok := v.([]any); ok {
				return nil, errors.New("array const is unsupported for HDF5")
			}
		case "enum":
			values, _ := v.([]any)
			for _, item := range values {
				if _, ok := item.([]any); ok {
					return nil, errors.New("array enum is unsupported for HDF5")
				}
			}
		case "minItems", "maxItems":
			n, err := unsignedNumber(v)
			if err != nil {
				return nil, err
			}
			if key == "minItems" {
				c.minItems = &n
			} else {
				c.maxItems = &n
			}
		}
	}
	if c.kind == "datatype" && (c.hasShape || c.scales != nil || c.dtype != nil && c.dtype.committed != "") {
		return nil, errors.New("named types require an inline definition without shape or scales")
	}
	if c.kind == "" && c.dtype == nil && !c.hasShape && c.scales == nil && c.attributes == nil && c.dimensions == nil && c.minItems == nil && c.maxItems == nil {
		return nil, nil
	}
	return c, nil
}

type violation string

func (e violation) KeywordPath() []string                   { return nil }
func (e violation) LocalizedString(*message.Printer) string { return string(e) }

func (c *constraint) Validate(ctx *js.ValidatorContext, _ any) {
	o := c.owner.root
	for _, name := range ctx.ValueLocation() {
		if o == nil {
			break
		}
		if name == attributePath {
			o = &object{children: o.attrs}
		} else {
			o = o.children[name]
		}
	}
	if o == nil {
		ctx.AddError(violation("no HDF5 object at this location"))
		return
	}
	if c.kind != "" && o.kind != c.kind {
		ctx.AddError(violation(fmt.Sprintf("expected %s, found %s", c.kind, o.kind)))
	}
	if c.scales != nil {
		if o.kind != "dataset" || c.owner.root.checkScales == nil {
			ctx.AddError(violation("dimension scales require a dataset"))
		} else if err := c.owner.root.checkScales("/"+strings.Join(ctx.ValueLocation(), "/"), c.scales); err != nil {
			ctx.AddError(violation(err.Error()))
		}
	}
	if c.dtype != nil {
		if p := c.dtype.committed; p != "" {
			var target *format.Object
			if lookup := c.owner.root.lookup; lookup != nil {
				target, _ = lookup(p)
			}
			if target == nil || target.Datatype == nil || o.dtype == nil || o.dtype.committed != target.Datatype.Committed {
				ctx.AddError(violation("expected committed datatype " + p))
			}
		} else if err := c.dtype.check(o.dtype); err != nil {
			ctx.AddError(violation(err.Error()))
		}
	}
	if err := o.shapeErrors[c]; err != nil {
		ctx.AddError(violation(err.Error()))
	}
	if len(o.shape) > 0 {
		if c.minItems != nil && o.shape[0] < *c.minItems {
			ctx.AddError(violation(fmt.Sprintf("expected at least %d items", *c.minItems)))
		}
		if c.maxItems != nil && o.shape[0] > *c.maxItems {
			ctx.AddError(violation(fmt.Sprintf("expected at most %d items", *c.maxItems)))
		}
	}
	if c.attributes != nil {
		attrs := make(map[string]any, len(o.attrs))
		for k, a := range o.attrs {
			attrs[k] = a.value
		}
		if err := ctx.Validate(c.attributes, attrs, []string{attributePath}); err != nil {
			ctx.AddErr(err)
		}
	}
}

func (s *Schema) Validate(src format.Source) error {
	if s == nil || s.schema == nil {
		return format.Check(src)
	}
	o, err := inspect(src, s.hasScales)
	if err != nil {
		return err
	}
	o.project()
	return s.validateObject(o)
}

func (s *Schema) validateObject(o *object) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.root = o
	defer func() { s.root = nil }()
	bind(s.schema, o, "", nil, bindings{})
	if err := s.schema.Validate(o.value); err != nil {
		var ve *js.ValidationError
		if errors.As(err, &ve) {
			return describe(ve)
		}
		return err
	}
	return nil
}

var printer = message.NewPrinter(message.MatchLanguage("en"))

func describe(e *js.ValidationError) error {
	if len(e.Causes) > 0 {
		msgs := make([]string, 0, len(e.Causes))
		for _, cause := range e.Causes {
			msgs = append(msgs, describe(cause).Error())
		}
		slices.Sort(msgs)
		return errors.New(strings.Join(slices.Compact(msgs), "; "))
	}
	path := "/" + strings.Join(e.InstanceLocation, "/")
	path = strings.ReplaceAll(path, attributePath+"/", "@")
	path = strings.ReplaceAll(path, attributePath, "@")
	return fmt.Errorf("%s: %s", path, strings.ReplaceAll(e.ErrorKind.LocalizedString(printer), attributePath, "@"))
}

// Bind names before JSON Schema evaluation: property order and short-circuit
// evaluation of alternatives must not affect dimension constraints. Evaluate
// each branch against its own copy of all unconditional sibling bindings.
func bind(s *js.Schema, o *object, path string, scope declarations, values bindings) {
	var branches []func()
	collect(s, o, path, scope, values, &branches)
	for _, branch := range branches {
		branch()
	}
}

func collect(s *js.Schema, o *object, path string, scope declarations, values bindings, branches *[]func()) {
	if s == nil {
		return
	}
	for _, ext := range s.Extensions {
		c := ext.(*constraint)
		if c.dimensions != nil {
			scope = maps.Clone(scope)
			if scope == nil {
				scope = declarations{}
			}
			for key, rule := range c.dimensions {
				scope[key] = declaration{path, rule}
			}
		}
		if c.hasShape {
			delete(o.shapeErrors, c)
			if err := c.matchShape(o, path, scope, values); err != nil {
				if o.shapeErrors == nil {
					o.shapeErrors = map[*constraint]error{}
				}
				o.shapeErrors[c] = err
			}
		}
		if c.attributes != nil {
			collect(c.attributes, &object{children: o.attrs}, path+"/"+attributePath, scope, values, branches)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(o.children)) {
		child := o.children[k]
		p := path + "/" + k
		matched := false
		if sub := s.Properties[k]; sub != nil {
			collect(sub, child, p, scope, values, branches)
			matched = true
		}
		for re, sub := range s.PatternProperties {
			if re.MatchString(k) {
				collect(sub, child, p, scope, values, branches)
				matched = true
			}
		}
		if !matched {
			if sub, ok := s.AdditionalProperties.(*js.Schema); ok {
				collect(sub, child, p, scope, values, branches)
			} else if s.AdditionalProperties == nil && s.UnevaluatedProperties != nil {
				collect(s.UnevaluatedProperties, child, p, scope, values, branches)
			}
		}
	}
	for _, sub := range s.AllOf {
		collect(sub, o, path, scope, values, branches)
	}
	for k, sub := range s.DependentSchemas {
		if o.children[k] != nil {
			collect(sub, o, path, scope, values, branches)
		}
	}
	for _, alternatives := range [][]*js.Schema{s.OneOf, s.AnyOf, {s.If, s.Then, s.Else, s.Not}} {
		for _, sub := range alternatives {
			if sub != nil {
				*branches = append(*branches, func() { bind(sub, o, path, scope, maps.Clone(values)) })
			}
		}
	}
}
