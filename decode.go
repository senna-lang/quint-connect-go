package quintconnect

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
)

// maxNestingDepth matches encoding/json in Go 1.26. A deeper value is invalid
// JSON, not an ITF value.
const maxNestingDepth = 10000

// internLimit bounds the per-parse string table. Repeated field names in a
// trace hit it; a high-cardinality input stops scanning instead of comparing
// every new string with every string already seen.
const internLimit = 32

// deepFallback is the nesting depth of one raw span at which that span is
// decoded with encoding/json instead of being scanned again. Common ITF
// values are far shallower. The bound keeps a deep spine linear.
const deepFallback = 32

// The decoder reads one JSON value with the same accept/reject rules as
// encoding/json (duplicate object keys keep the last value, JSON number
// grammar, string escapes, UTF-16 surrogate pairs, and the nesting limit).
// Common values are scanned directly. A raw span deeper than deepFallback is
// handed to encoding/json once and is not scanned again. Nothing is cached
// across calls.
//
// #meta is trace metadata. Its contents are syntax-checked and then omitted.
// They are not validated as ITF, and a #meta key still counts when deciding
// whether an object is a tagged value. Every other field of a state is
// validated, including fields the caller will not observe.
//
// Integers are exact. A value that fits in int64 is stored inline; a larger
// value stays a *big.Int.

type decoder struct {
	data    []byte
	i       int
	end     int
	depth   int
	arena   *fieldArena
	keep    []string
	keepIdx map[string]struct{}
}

// fieldArena is the backing store for record fields of one parse. Records
// take subslices, so one trace does not allocate a slice per object. It is
// not retained after the values that reference it.
type fieldArena struct {
	buf  []field
	strs [internLimit]string
	nstr int
}

func (a *fieldArena) alloc(n int) []field {
	if n == 0 {
		return nil
	}
	if a == nil {
		return make([]field, n)
	}
	if cap(a.buf)-len(a.buf) < n {
		capn := max(cap(a.buf)*2, len(a.buf)+n, 32)
		next := make([]field, len(a.buf), capn)
		copy(next, a.buf)
		a.buf = next
	}
	start := len(a.buf)
	a.buf = a.buf[:start+n]
	return a.buf[start : start+n : start+n]
}

func (d *decoder) child(raw []byte) decoder {
	return decoder{
		data:    raw,
		end:     len(raw),
		arena:   d.arena,
		keep:    d.keep,
		keepIdx: d.keepIdx,
	}
}

type rawField struct {
	key   string
	raw   []byte
	depth int
}

type rawSpan struct {
	raw   []byte
	depth int
}

func parseOne(data []byte) (Value, error) {
	d := decoder{data: data, end: len(data), arena: &fieldArena{buf: make([]field, 0, 8)}}
	d.skipSpace()
	if d.i >= d.end {
		return Value{}, d.err("empty input")
	}
	v, err := d.parseITF()
	if err != nil {
		return Value{}, err
	}
	if err := d.finish(); err != nil {
		return Value{}, err
	}
	return v, nil
}

func parseTrace(data []byte) ([]Value, error) {
	return parseTraceKeep(data, nil)
}

func parseTraceKeep(data []byte, keep []string) ([]Value, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, fmt.Errorf("%w: empty input", ErrEmptyCorpus)
	}
	d := decoder{data: data, end: len(data), keep: keep}
	if len(keep) >= wideRecordLimit {
		d.keepIdx = make(map[string]struct{}, len(keep))
		for _, name := range keep {
			d.keepIdx[name] = struct{}{}
		}
	}
	d.skipSpace()
	if d.i >= d.end {
		return nil, fmt.Errorf("%w: empty input", ErrEmptyCorpus)
	}
	if d.data[d.i] != '{' {
		if _, err := d.skipValue(); err != nil {
			return nil, err
		}
		if err := d.finish(); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("%w: trace", ErrMissingField)
	}
	var stack [8]rawField
	fields, err := d.scanFields(stack[:0])
	if err != nil {
		return nil, err
	}
	if err := d.finish(); err != nil {
		return nil, err
	}
	var statesRaw []byte
	found := false
	for _, f := range fields {
		if f.key == "states" {
			statesRaw = f.raw
			found = true
		}
	}
	if !found {
		return nil, fmt.Errorf("%w: states", ErrMissingField)
	}
	d.arena = &fieldArena{buf: make([]field, 0, 32)}
	states, err := d.parseStates(statesRaw)
	if err != nil {
		return nil, err
	}
	if len(states) == 0 {
		return nil, fmt.Errorf("%w: trace has no states", ErrEmptyCorpus)
	}
	return states, nil
}

func (d *decoder) parseStates(raw []byte) ([]Value, error) {
	sub := d.child(raw)
	sub.skipSpace()
	if sub.i >= sub.end {
		return nil, fmt.Errorf("%w: states", ErrMissingField)
	}
	switch sub.data[sub.i] {
	case 'n':
		if err := sub.expect("null"); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("%w: states", ErrMissingField)
	case '[':
	default:
		return nil, fmt.Errorf("%w: states", ErrMissingField)
	}
	sub.i++
	if err := sub.pushDepth(); err != nil {
		return nil, err
	}
	sub.skipSpace()
	if sub.consumeIf(']') {
		sub.popDepth()
		return nil, nil
	}
	var states []Value
	for {
		v, err := sub.parseStateHere()
		if err != nil {
			sub.popDepth()
			return nil, err
		}
		if v.kind != kindRecord {
			sub.popDepth()
			return nil, fmt.Errorf("%w: state %d", ErrMissingField, len(states))
		}
		states = append(states, v)
		sub.skipSpace()
		if sub.consumeIf(']') {
			sub.popDepth()
			return states, nil
		}
		if err := sub.consume(','); err != nil {
			sub.popDepth()
			return nil, err
		}
		sub.skipSpace()
		if sub.i < sub.end && sub.data[sub.i] == ']' {
			sub.popDepth()
			return nil, sub.err("trailing comma")
		}
	}
}

func (d *decoder) parseStateHere() (Value, error) {
	d.skipSpace()
	if d.i >= d.end {
		return Value{}, d.err("empty value")
	}
	if d.keep == nil || d.data[d.i] != '{' {
		return d.parseITF()
	}
	var stack [8]rawField
	fields, err := d.scanFields(stack[:0])
	if err != nil {
		return Value{}, err
	}
	if len(fields) == 1 {
		switch fields[0].key {
		case "#bigint", "#tup", "#set", "#map", "#unserializable":
			return d.parseTagged(fields[0].key, fields[0].raw)
		}
	}
	for _, f := range fields {
		if len(f.key) > 0 && f.key[0] == '#' && f.key != "#meta" {
			return Value{}, fmt.Errorf("%w: %s", ErrUnsupportedType, f.key)
		}
	}
	n := 0
	for _, f := range fields {
		if f.key != "#meta" && d.keepHas(f.key) {
			n++
		}
	}
	out := d.arena.alloc(n)
	i := 0
	for _, f := range fields {
		if f.key == "#meta" {
			continue
		}
		if !d.keepHas(f.key) {
			if err := d.validateSlice(f.raw, f.depth); err != nil {
				return Value{}, err
			}
			continue
		}
		v, err := d.parseITFSlice(f.raw, f.depth)
		if err != nil {
			return Value{}, err
		}
		out[i] = field{name: f.key, val: v}
		i++
	}
	return indexRecord(out), nil
}

func containsName(names []string, key string) bool {
	for _, n := range names {
		if n == key {
			return true
		}
	}
	return false
}

func (d *decoder) keepHas(key string) bool {
	if d.keepIdx != nil {
		_, ok := d.keepIdx[key]
		return ok
	}
	return containsName(d.keep, key)
}

func (d *decoder) validateSlice(raw []byte, depth int) error {
	if depth > deepFallback {
		_, err := parseITFStdlib(raw)
		return err
	}
	sub := d.child(raw)
	sub.skipSpace()
	if sub.i >= sub.end {
		return sub.err("empty value")
	}
	if err := sub.validate(); err != nil {
		return err
	}
	sub.skipSpace()
	if sub.i != sub.end {
		return sub.err("trailing in value")
	}
	return nil
}

func (d *decoder) validate() error {
	d.skipSpace()
	if d.i >= d.end {
		return d.err("unexpected end")
	}
	switch d.data[d.i] {
	case '{':
		var stack [8]rawField
		fields, err := d.scanFields(stack[:0])
		if err != nil {
			return err
		}
		return d.validateObject(fields)
	case '[':
		return d.validateList()
	case '"':
		return d.skipString()
	case 't':
		return d.expect("true")
	case 'f':
		return d.expect("false")
	case 'n':
		if err := d.expect("null"); err != nil {
			return err
		}
		return fmt.Errorf("%w: null", ErrUnsupportedType)
	default:
		if d.data[d.i] == '-' || isDigit(d.data[d.i]) {
			start := d.i
			if err := d.skipNumber(); err != nil {
				return err
			}
			lit := d.data[start:d.i]
			if !isIntegerLiteralBytes(lit) {
				return fmt.Errorf("%w: JSON number %s", ErrUnsupportedType, lit)
			}
			return nil
		}
		return d.err("invalid value")
	}
}

func (d *decoder) validateObject(fields []rawField) error {
	if len(fields) == 1 {
		switch fields[0].key {
		case "#bigint", "#tup", "#set", "#map", "#unserializable":
			return d.validateTagged(fields[0].key, fields[0].raw)
		}
	}
	for _, f := range fields {
		if len(f.key) > 0 && f.key[0] == '#' && f.key != "#meta" {
			return fmt.Errorf("%w: %s", ErrUnsupportedType, f.key)
		}
	}
	for _, f := range fields {
		if f.key == "#meta" {
			continue
		}
		if err := d.validateSlice(f.raw, f.depth); err != nil {
			return err
		}
	}
	return nil
}

func (d *decoder) validateTagged(tag string, raw []byte) error {
	sub := d.child(raw)
	sub.skipSpace()
	switch tag {
	case "#unserializable":
		if sub.i >= sub.end {
			return sub.err("unserializable")
		}
		if _, err := sub.skipValue(); err != nil {
			return err
		}
		return fmt.Errorf("%w: #unserializable", ErrUnsupportedType)
	case "#bigint":
		_, err := sub.parseBigint()
		return err
	case "#tup", "#set":
		if sub.i >= sub.end || sub.data[sub.i] != '[' {
			return fmt.Errorf("%w: expected array", ErrUnsupportedType)
		}
		return sub.validateList()
	case "#map":
		_, err := sub.parseMapPayload()
		return err
	default:
		return fmt.Errorf("%w: %s", ErrUnsupportedType, tag)
	}
}

func (d *decoder) validateList() error {
	spans, err := d.readArraySpans()
	if err != nil {
		return err
	}
	for _, sp := range spans {
		if err := d.validateSlice(sp.raw, sp.depth); err != nil {
			return err
		}
	}
	return nil
}

func (d *decoder) parseITFSlice(raw []byte, depth int) (Value, error) {
	if depth > deepFallback {
		return parseITFStdlib(raw)
	}
	sub := d.child(raw)
	sub.skipSpace()
	if sub.i >= sub.end {
		return Value{}, sub.err("empty value")
	}
	v, err := sub.parseITF()
	if err != nil {
		return Value{}, err
	}
	sub.skipSpace()
	if sub.i != sub.end {
		return Value{}, sub.err("trailing in value")
	}
	return v, nil
}

func (d *decoder) parseITF() (Value, error) {
	d.skipSpace()
	if d.i >= d.end {
		return Value{}, d.err("unexpected end")
	}
	switch d.data[d.i] {
	case '{':
		var stack [8]rawField
		fields, err := d.scanFields(stack[:0])
		if err != nil {
			return Value{}, err
		}
		return d.finishObject(fields)
	case '[':
		elems, err := d.parseList()
		if err != nil {
			return Value{}, err
		}
		return Value{kind: kindList, elems: elems}, nil
	case '"':
		s, err := d.parseString()
		if err != nil {
			return Value{}, err
		}
		return Value{kind: kindString, s: s}, nil
	case 't':
		if err := d.expect("true"); err != nil {
			return Value{}, err
		}
		return Value{kind: kindBool, b: true}, nil
	case 'f':
		if err := d.expect("false"); err != nil {
			return Value{}, err
		}
		return Value{kind: kindBool, b: false}, nil
	case 'n':
		if err := d.expect("null"); err != nil {
			return Value{}, err
		}
		return Value{}, fmt.Errorf("%w: null", ErrUnsupportedType)
	default:
		if d.data[d.i] == '-' || isDigit(d.data[d.i]) {
			return d.parseNumber()
		}
		return Value{}, d.err("invalid value")
	}
}

func (d *decoder) finish() error {
	d.skipSpace()
	if d.i >= d.end {
		return nil
	}
	if isValueStart(d.data[d.i]) {
		return fmt.Errorf("quintconnect: trailing JSON value")
	}
	return d.err("trailing data")
}

func (d *decoder) scanFields(dst []rawField) ([]rawField, error) {
	if d.i >= d.end || d.data[d.i] != '{' {
		return nil, d.err("object")
	}
	d.i++
	if err := d.pushDepth(); err != nil {
		return nil, err
	}
	fields := dst
	var index map[string]int
	d.skipSpace()
	if d.consumeIf('}') {
		d.popDepth()
		return fields, nil
	}
	for {
		key, err := d.parseString()
		if err != nil {
			d.popDepth()
			return nil, err
		}
		d.skipSpace()
		if err := d.consume(':'); err != nil {
			d.popDepth()
			return nil, err
		}
		d.skipSpace()
		start := d.i
		depth, err := d.skipValue()
		if err != nil {
			d.popDepth()
			return nil, err
		}
		fields, index = upsertField(fields, index, key, d.data[start:d.i], depth)
		d.skipSpace()
		if d.consumeIf('}') {
			d.popDepth()
			return fields, nil
		}
		if err := d.consume(','); err != nil {
			d.popDepth()
			return nil, err
		}
		d.skipSpace()
		if d.i < d.end && d.data[d.i] == '}' {
			d.popDepth()
			return nil, d.err("trailing comma")
		}
	}
}

func upsertField(fields []rawField, index map[string]int, key string, raw []byte, depth int) ([]rawField, map[string]int) {
	if index != nil {
		if i, ok := index[key]; ok {
			fields[i].raw = raw
			fields[i].depth = depth
			return fields, index
		}
		index[key] = len(fields)
		return append(fields, rawField{key: key, raw: raw, depth: depth}), index
	}
	if len(fields) < wideRecordLimit {
		for i := range fields {
			if fields[i].key == key {
				fields[i].raw = raw
				fields[i].depth = depth
				return fields, nil
			}
		}
		return append(fields, rawField{key: key, raw: raw, depth: depth}), nil
	}
	index = make(map[string]int, len(fields)*2)
	for i := range fields {
		index[fields[i].key] = i
	}
	if i, ok := index[key]; ok {
		fields[i].raw = raw
		fields[i].depth = depth
		return fields, index
	}
	index[key] = len(fields)
	return append(fields, rawField{key: key, raw: raw, depth: depth}), index
}

func (d *decoder) finishObject(fields []rawField) (Value, error) {
	if len(fields) == 1 {
		switch fields[0].key {
		case "#bigint", "#tup", "#set", "#map", "#unserializable":
			return d.parseTagged(fields[0].key, fields[0].raw)
		}
	}
	for _, f := range fields {
		if len(f.key) > 0 && f.key[0] == '#' && f.key != "#meta" {
			return Value{}, fmt.Errorf("%w: %s", ErrUnsupportedType, f.key)
		}
	}
	n := 0
	for _, f := range fields {
		if f.key != "#meta" {
			n++
		}
	}
	if n == 0 {
		return Value{kind: kindRecord}, nil
	}
	out := d.arena.alloc(n)
	i := 0
	for _, f := range fields {
		if f.key == "#meta" {
			continue
		}
		v, err := d.parseITFSlice(f.raw, f.depth)
		if err != nil {
			return Value{}, err
		}
		out[i] = field{name: f.key, val: v}
		i++
	}
	return indexRecord(out), nil
}

func (d *decoder) parseTagged(tag string, raw []byte) (Value, error) {
	sub := d.child(raw)
	sub.skipSpace()
	switch tag {
	case "#unserializable":
		if sub.i >= sub.end {
			return Value{}, sub.err("unserializable")
		}
		if _, err := sub.skipValue(); err != nil {
			return Value{}, err
		}
		return Value{}, fmt.Errorf("%w: #unserializable", ErrUnsupportedType)
	case "#bigint":
		return sub.parseBigint()
	case "#tup":
		elems, err := sub.parseTaggedArray()
		if err != nil {
			return Value{}, err
		}
		return Value{kind: kindTuple, elems: elems}, nil
	case "#set":
		elems, err := sub.parseTaggedArray()
		if err != nil {
			return Value{}, err
		}
		return Value{kind: kindSet, elems: canonicalSet(elems)}, nil
	case "#map":
		return sub.parseMapPayload()
	default:
		return Value{}, fmt.Errorf("%w: %s", ErrUnsupportedType, tag)
	}
}

func (d *decoder) parseBigint() (Value, error) {
	d.skipSpace()
	if d.i >= d.end || d.data[d.i] != '"' {
		return Value{}, fmt.Errorf("%w: #bigint", ErrUnsupportedType)
	}
	start := d.i
	if err := d.skipString(); err != nil {
		return Value{}, fmt.Errorf("%w: #bigint", ErrUnsupportedType)
	}
	raw := d.data[start:d.i]
	inner := raw[1 : len(raw)-1]
	var v Value
	var err error
	if bytes.IndexByte(inner, '\\') >= 0 {
		s, ok := unquote(raw)
		if !ok || !isIntegerLiteral(s) {
			return Value{}, fmt.Errorf("%w: #bigint", ErrUnsupportedType)
		}
		v, err = intFromLiteralBytes([]byte(s))
	} else if !isIntegerLiteralBytes(inner) {
		return Value{}, fmt.Errorf("%w: #bigint", ErrUnsupportedType)
	} else {
		v, err = intFromLiteralBytes(inner)
	}
	if err != nil {
		return Value{}, fmt.Errorf("%w: #bigint", ErrUnsupportedType)
	}
	return v, nil
}

func (d *decoder) parseTaggedArray() ([]Value, error) {
	if d.i >= d.end || d.data[d.i] != '[' {
		return nil, fmt.Errorf("%w: expected array", ErrUnsupportedType)
	}
	return d.parseList()
}

func (d *decoder) parseList() ([]Value, error) {
	spans, err := d.readArraySpans()
	if err != nil {
		return nil, err
	}
	if len(spans) == 0 {
		return nil, nil
	}
	elems := make([]Value, len(spans))
	for i, sp := range spans {
		v, err := d.parseITFSlice(sp.raw, sp.depth)
		if err != nil {
			return nil, err
		}
		elems[i] = v
	}
	return elems, nil
}

func (d *decoder) parseMapPayload() (Value, error) {
	if d.i >= d.end || d.data[d.i] != '[' {
		return Value{}, fmt.Errorf("%w: #map", ErrUnsupportedType)
	}
	spans, err := d.readArraySpans()
	if err != nil {
		return Value{}, err
	}
	pairs := make([]pair, len(spans))
	for i, sp := range spans {
		ed := d.child(sp.raw)
		ed.skipSpace()
		if ed.i >= ed.end || ed.data[ed.i] != '[' {
			return Value{}, fmt.Errorf("%w: #map entry", ErrUnsupportedType)
		}
		entry, err := ed.readArraySpans()
		if err != nil {
			return Value{}, err
		}
		if len(entry) != 2 {
			return Value{}, fmt.Errorf("%w: #map entry", ErrUnsupportedType)
		}
		k, err := d.parseITFSlice(entry[0].raw, entry[0].depth)
		if err != nil {
			return Value{}, err
		}
		v, err := d.parseITFSlice(entry[1].raw, entry[1].depth)
		if err != nil {
			return Value{}, err
		}
		pairs[i] = pair{key: k, val: v}
	}
	canon, err := canonicalMap(pairs)
	if err != nil {
		return Value{}, err
	}
	return Value{kind: kindMap, pairs: canon}, nil
}

func (d *decoder) readArraySpans() ([]rawSpan, error) {
	if d.i >= d.end || d.data[d.i] != '[' {
		return nil, d.err("array")
	}
	d.i++
	if err := d.pushDepth(); err != nil {
		return nil, err
	}
	d.skipSpace()
	if d.consumeIf(']') {
		d.popDepth()
		return nil, nil
	}
	var spans []rawSpan
	for {
		d.skipSpace()
		start := d.i
		depth, err := d.skipValue()
		if err != nil {
			d.popDepth()
			return nil, err
		}
		spans = append(spans, rawSpan{raw: d.data[start:d.i], depth: depth})
		d.skipSpace()
		if d.consumeIf(']') {
			d.popDepth()
			return spans, nil
		}
		if err := d.consume(','); err != nil {
			d.popDepth()
			return nil, err
		}
		d.skipSpace()
		if d.i < d.end && d.data[d.i] == ']' {
			d.popDepth()
			return nil, d.err("trailing comma")
		}
	}
}

func (d *decoder) parseNumber() (Value, error) {
	start := d.i
	if err := d.skipNumber(); err != nil {
		return Value{}, err
	}
	lit := d.data[start:d.i]
	if !isIntegerLiteralBytes(lit) {
		return Value{}, fmt.Errorf("%w: JSON number %s", ErrUnsupportedType, lit)
	}
	return intFromLiteralBytes(lit)
}

func (d *decoder) skipValue() (int, error) {
	d.skipSpace()
	if d.i >= d.end {
		return 0, d.err("unexpected end")
	}
	switch c := d.data[d.i]; c {
	case '{':
		return d.skipContainer('{', '}')
	case '[':
		return d.skipContainer('[', ']')
	case '"':
		return 1, d.skipString()
	case 't':
		return 1, d.expect("true")
	case 'f':
		return 1, d.expect("false")
	case 'n':
		return 1, d.expect("null")
	default:
		if c == '-' || isDigit(c) {
			return 1, d.skipNumber()
		}
		return 0, d.err("invalid value")
	}
}

func (d *decoder) skipContainer(open, close byte) (int, error) {
	if d.i >= d.end || d.data[d.i] != open {
		return 0, d.err("container")
	}
	d.i++
	if err := d.pushDepth(); err != nil {
		return 0, err
	}
	d.skipSpace()
	if d.consumeIf(close) {
		d.popDepth()
		return 1, nil
	}
	maxChild := 0
	for {
		if open == '{' {
			if err := d.skipString(); err != nil {
				d.popDepth()
				return 0, err
			}
			d.skipSpace()
			if err := d.consume(':'); err != nil {
				d.popDepth()
				return 0, err
			}
		}
		child, err := d.skipValue()
		if err != nil {
			d.popDepth()
			return 0, err
		}
		if child > maxChild {
			maxChild = child
		}
		d.skipSpace()
		if d.consumeIf(close) {
			d.popDepth()
			return maxChild + 1, nil
		}
		if err := d.consume(','); err != nil {
			d.popDepth()
			return 0, err
		}
		d.skipSpace()
		if d.i < d.end && d.data[d.i] == close {
			d.popDepth()
			return 0, d.err("trailing comma")
		}
	}
}

func (d *decoder) skipNumber() error {
	if d.i >= d.end {
		return d.err("number")
	}
	if d.data[d.i] == '-' {
		d.i++
		if d.i >= d.end {
			return d.err("number")
		}
	}
	if d.data[d.i] == '0' {
		d.i++
	} else if isDigit(d.data[d.i]) && d.data[d.i] != '0' {
		d.i++
		for d.i < d.end && isDigit(d.data[d.i]) {
			d.i++
		}
	} else {
		return d.err("number")
	}
	if d.i < d.end && d.data[d.i] == '.' {
		d.i++
		if d.i >= d.end || !isDigit(d.data[d.i]) {
			return d.err("fraction")
		}
		for d.i < d.end && isDigit(d.data[d.i]) {
			d.i++
		}
	}
	if d.i < d.end && (d.data[d.i] == 'e' || d.data[d.i] == 'E') {
		d.i++
		if d.i < d.end && (d.data[d.i] == '+' || d.data[d.i] == '-') {
			d.i++
		}
		if d.i >= d.end || !isDigit(d.data[d.i]) {
			return d.err("exponent")
		}
		for d.i < d.end && isDigit(d.data[d.i]) {
			d.i++
		}
	}
	return nil
}

func (d *decoder) skipString() error {
	if d.i >= d.end || d.data[d.i] != '"' {
		return d.err("string")
	}
	d.i++
	for d.i < d.end {
		c := d.data[d.i]
		if c == '"' {
			d.i++
			return nil
		}
		if c == '\\' {
			d.i++
			if d.i >= d.end {
				return d.err("escape")
			}
			switch d.data[d.i] {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
				d.i++
			case 'u':
				if d.i+4 >= d.end {
					return d.err("hex")
				}
				for k := 1; k <= 4; k++ {
					if !isHex(d.data[d.i+k]) {
						return d.err("hex")
					}
				}
				d.i += 5
			default:
				return d.err("escape")
			}
			continue
		}
		if c < 0x20 {
			return d.err("control")
		}
		d.i++
	}
	return d.err("unterminated string")
}

func (d *decoder) parseString() (string, error) {
	start := d.i
	if err := d.skipString(); err != nil {
		return "", err
	}
	raw := d.data[start:d.i]
	if inner, ok := asciiString(raw); ok {
		if d.arena != nil {
			return d.arena.intern(inner), nil
		}
		return string(inner), nil
	}
	s, ok := unquote(raw)
	if !ok {
		return "", d.err("string")
	}
	if d.arena != nil {
		return d.arena.intern([]byte(s)), nil
	}
	return s, nil
}

func asciiString(raw []byte) ([]byte, bool) {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return nil, false
	}
	inner := raw[1 : len(raw)-1]
	for _, c := range inner {
		if c == '\\' || c >= 0x80 {
			return nil, false
		}
	}
	return inner, true
}

func (a *fieldArena) intern(b []byte) string {
	n := a.nstr
	for i := range n {
		s := a.strs[i]
		if len(s) == len(b) && stringBytesEqual(s, b) {
			return s
		}
	}
	s := string(b)
	if n < internLimit {
		a.strs[n] = s
		a.nstr = n + 1
	}
	return s
}

func stringBytesEqual(s string, b []byte) bool {
	for i := range b {
		if s[i] != b[i] {
			return false
		}
	}
	return true
}

func (d *decoder) expect(lit string) error {
	if d.i+len(lit) > d.end || string(d.data[d.i:d.i+len(lit)]) != lit {
		return d.err(lit)
	}
	d.i += len(lit)
	return nil
}

func (d *decoder) consume(c byte) error {
	if d.i >= d.end || d.data[d.i] != c {
		return d.err(string(c))
	}
	d.i++
	return nil
}

func (d *decoder) consumeIf(c byte) bool {
	if d.i < d.end && d.data[d.i] == c {
		d.i++
		return true
	}
	return false
}

func (d *decoder) skipSpace() {
	for d.i < d.end {
		switch d.data[d.i] {
		case ' ', '\t', '\n', '\r':
			d.i++
		default:
			return
		}
	}
}

func (d *decoder) pushDepth() error {
	d.depth++
	if d.depth > maxNestingDepth {
		return d.err("exceeded max depth")
	}
	return nil
}

func (d *decoder) popDepth() { d.depth-- }

func (d *decoder) err(msg string) error {
	return fmt.Errorf("quintconnect: invalid JSON at %d: %s", d.i, msg)
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func isHex(c byte) bool {
	return isDigit(c) || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func isValueStart(c byte) bool {
	switch c {
	case '{', '[', '"', 't', 'f', 'n', '-':
		return true
	default:
		return isDigit(c)
	}
}

func isIntegerLiteral(s string) bool {
	return isIntegerLiteralBytes([]byte(s))
}

func isIntegerLiteralBytes(s []byte) bool {
	if len(s) == 0 || (len(s) == 1 && s[0] == '-') {
		return false
	}
	if s[0] == '-' {
		s = s[1:]
	}
	if len(s) == 0 {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func intFromLiteral(s string) (Value, error) {
	return intFromLiteralBytes([]byte(s))
}

func intFromLiteralBytes(raw []byte) (Value, error) {
	if n, ok := parseInt64(raw); ok {
		return Value{kind: kindInt, n: n}, nil
	}
	i, ok := new(big.Int).SetString(string(raw), 10)
	if !ok {
		return Value{}, fmt.Errorf("%w: JSON number %s", ErrUnsupportedType, raw)
	}
	if i.IsInt64() {
		return Value{kind: kindInt, n: i.Int64()}, nil
	}
	return Value{kind: kindInt, i: i}, nil
}

func parseInt64(raw []byte) (int64, bool) {
	if len(raw) == 0 {
		return 0, false
	}
	neg := false
	if raw[0] == '-' {
		neg = true
		raw = raw[1:]
	}
	if len(raw) == 0 {
		return 0, false
	}
	const lim = uint64(1 << 63)
	var n uint64
	for _, c := range raw {
		if c < '0' || c > '9' {
			return 0, false
		}
		d := uint64(c - '0')
		if n > lim/10 || (n == lim/10 && d > lim%10) {
			return 0, false
		}
		n = n*10 + d
	}
	if neg {
		if n == lim {
			return int64(-1) << 63, true
		}
		return -int64(n), true
	}
	if n >= lim {
		return 0, false
	}
	return int64(n), true
}

// unquote decodes one JSON string. asciiString handles the fast path;
// escapes and non-ASCII bytes go through encoding/json.
func unquote(s []byte) (string, bool) {
	var out string
	if err := json.Unmarshal(s, &out); err != nil {
		return "", false
	}
	return out, true
}

func parseITFStdlib(raw []byte) (Value, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return Value{}, err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		if err == nil {
			return Value{}, fmt.Errorf("quintconnect: trailing JSON value")
		}
		return Value{}, err
	}
	return valueFromAny(v)
}

func valueFromAny(raw any) (Value, error) {
	switch x := raw.(type) {
	case bool:
		return Value{kind: kindBool, b: x}, nil
	case string:
		return Value{kind: kindString, s: x}, nil
	case json.Number:
		lit := string(x)
		if !isIntegerLiteral(lit) {
			return Value{}, fmt.Errorf("%w: JSON number %s", ErrUnsupportedType, lit)
		}
		return intFromLiteral(lit)
	case []any:
		if len(x) == 0 {
			return Value{kind: kindList}, nil
		}
		elems := make([]Value, len(x))
		for i, e := range x {
			v, err := valueFromAny(e)
			if err != nil {
				return Value{}, err
			}
			elems[i] = v
		}
		return Value{kind: kindList, elems: elems}, nil
	case map[string]any:
		return objectFromAny(x)
	case nil:
		return Value{}, fmt.Errorf("%w: null", ErrUnsupportedType)
	default:
		return Value{}, fmt.Errorf("%w: %T", ErrUnsupportedType, raw)
	}
}

func objectFromAny(obj map[string]any) (Value, error) {
	if len(obj) == 1 {
		for k, raw := range obj {
			switch k {
			case "#bigint", "#tup", "#set", "#map", "#unserializable":
				return taggedFromAny(k, raw)
			}
		}
	}
	for k := range obj {
		if len(k) > 0 && k[0] == '#' && k != "#meta" {
			return Value{}, fmt.Errorf("%w: %s", ErrUnsupportedType, k)
		}
	}
	n := 0
	for k := range obj {
		if k != "#meta" {
			n++
		}
	}
	if n == 0 {
		return Value{kind: kindRecord}, nil
	}
	fields := make([]field, 0, n)
	for k, raw := range obj {
		if k == "#meta" {
			continue
		}
		v, err := valueFromAny(raw)
		if err != nil {
			return Value{}, err
		}
		fields = append(fields, field{name: k, val: v})
	}
	return indexRecord(fields), nil
}

func taggedFromAny(tag string, raw any) (Value, error) {
	switch tag {
	case "#unserializable":
		return Value{}, fmt.Errorf("%w: #unserializable", ErrUnsupportedType)
	case "#bigint":
		s, ok := raw.(string)
		if !ok || !isIntegerLiteral(s) {
			return Value{}, fmt.Errorf("%w: #bigint", ErrUnsupportedType)
		}
		v, err := intFromLiteral(s)
		if err != nil {
			return Value{}, fmt.Errorf("%w: #bigint", ErrUnsupportedType)
		}
		return v, nil
	case "#tup":
		elems, err := arrayFromAny(raw)
		if err != nil {
			return Value{}, err
		}
		return Value{kind: kindTuple, elems: elems}, nil
	case "#set":
		elems, err := arrayFromAny(raw)
		if err != nil {
			return Value{}, err
		}
		return Value{kind: kindSet, elems: canonicalSet(elems)}, nil
	case "#map":
		return mapFromAny(raw)
	default:
		return Value{}, fmt.Errorf("%w: %s", ErrUnsupportedType, tag)
	}
}

func arrayFromAny(raw any) ([]Value, error) {
	arr, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("%w: expected array", ErrUnsupportedType)
	}
	if len(arr) == 0 {
		return nil, nil
	}
	elems := make([]Value, len(arr))
	for i, e := range arr {
		v, err := valueFromAny(e)
		if err != nil {
			return nil, err
		}
		elems[i] = v
	}
	return elems, nil
}

func mapFromAny(raw any) (Value, error) {
	arr, ok := raw.([]any)
	if !ok {
		return Value{}, fmt.Errorf("%w: #map", ErrUnsupportedType)
	}
	pairs := make([]pair, len(arr))
	for i, e := range arr {
		entry, ok := e.([]any)
		if !ok || len(entry) != 2 {
			return Value{}, fmt.Errorf("%w: #map entry", ErrUnsupportedType)
		}
		k, err := valueFromAny(entry[0])
		if err != nil {
			return Value{}, err
		}
		v, err := valueFromAny(entry[1])
		if err != nil {
			return Value{}, err
		}
		pairs[i] = pair{key: k, val: v}
	}
	canon, err := canonicalMap(pairs)
	if err != nil {
		return Value{}, err
	}
	return Value{kind: kindMap, pairs: canon}, nil
}
