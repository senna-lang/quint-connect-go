package quintconnect

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"strings"
)

type kind uint8

const (
	kindInvalid kind = iota
	kindInt
	kindBool
	kindString
	kindList
	kindTuple
	kindSet
	kindMap
	kindRecord
)

// Value is one ITF value. Integers are exact: JSON numbers are never read as
// float64, and #bigint strings are kept in full. Lists, tuples, sets, maps,
// and records stay distinct. Sets and maps are stored in canonical order.
// MarshalJSON writes canonical tagged ITF.
type Value struct {
	kind  kind
	i     *big.Int
	b     bool
	s     string
	elems []Value
	pairs []pair
	rec   map[string]Value
}

type pair struct {
	key Value
	val Value
}

// Int64 returns an exact integer value.
func Int64(n int64) Value {
	return Value{kind: kindInt, i: big.NewInt(n)}
}

// Integer returns an exact integer value. n is copied. n must be non-nil.
func Integer(n *big.Int) Value {
	if n == nil {
		panic("quintconnect: nil integer")
	}
	return Value{kind: kindInt, i: new(big.Int).Set(n)}
}

// String returns a string value.
func String(s string) Value {
	return Value{kind: kindString, s: s}
}

// Bool returns a boolean value.
func Bool(b bool) Value {
	return Value{kind: kindBool, b: b}
}

// List returns a list. Element order is significant. elems are copied.
func List(elems ...Value) Value {
	return Value{kind: kindList, elems: append([]Value(nil), elems...)}
}

// Tuple returns a tuple. Element order is significant. elems are copied.
func Tuple(elems ...Value) Value {
	return Value{kind: kindTuple, elems: append([]Value(nil), elems...)}
}

// Set returns a canonical set. Order is not significant, and a repeated
// element is stored once. elems are copied.
func Set(elems ...Value) Value {
	return Value{kind: kindSet, elems: canonicalSet(elems)}
}

// Map returns a canonical map. kvs is key, value, key, value, and so on.
// Order is not significant. A key repeated with the same value is stored
// once. A key repeated with a different value is an error: the entry is
// ambiguous and is not resolved by position.
func Map(kvs ...Value) (Value, error) {
	if len(kvs)%2 != 0 {
		return Value{}, fmt.Errorf("quintconnect: map requires an even number of arguments")
	}
	pairs := make([]pair, len(kvs)/2)
	for i := 0; i < len(kvs); i += 2 {
		pairs[i/2] = pair{key: kvs[i], val: kvs[i+1]}
	}
	canon, err := canonicalMap(pairs)
	if err != nil {
		return Value{}, err
	}
	return Value{kind: kindMap, pairs: canon}, nil
}

// Record returns a record. Field names must not start with "#". fields is
// copied. A nil map is an empty record.
func Record(fields map[string]Value) Value {
	rec := make(map[string]Value, len(fields))
	for k, fv := range fields {
		if strings.HasPrefix(k, "#") {
			panic("quintconnect: record field starts with #")
		}
		rec[k] = fv
	}
	return Value{kind: kindRecord, rec: rec}
}

// AsInteger reports the exact integer, copied. ok is false when v is not an integer.
func (v Value) AsInteger() (*big.Int, bool) {
	if v.kind != kindInt || v.i == nil {
		return nil, false
	}
	return new(big.Int).Set(v.i), true
}

// AsInt64 reports the integer when it fits in int64. It returns an error
// instead of truncating.
func (v Value) AsInt64() (int64, error) {
	i, ok := v.AsInteger()
	if !ok {
		return 0, fmt.Errorf("quintconnect: value is not an integer")
	}
	if !i.IsInt64() {
		return 0, fmt.Errorf("quintconnect: integer %s does not fit in int64", i)
	}
	return i.Int64(), nil
}

// AsString reports the string. ok is false when v is not a string.
func (v Value) AsString() (string, bool) {
	if v.kind != kindString {
		return "", false
	}
	return v.s, true
}

// AsBool reports the boolean. ok is false when v is not a boolean.
func (v Value) AsBool() (bool, bool) {
	if v.kind != kindBool {
		return false, false
	}
	return v.b, true
}

// Equal reports exact equality. Sets and maps are stored canonically, so
// comparison does not depend on the order in which elements were written.
// A repeated set element is one element. A map key is stored once.
func (v Value) Equal(o Value) bool {
	if v.kind != o.kind {
		return false
	}
	switch v.kind {
	case kindInt:
		return v.i != nil && o.i != nil && v.i.Cmp(o.i) == 0
	case kindBool:
		return v.b == o.b
	case kindString:
		return v.s == o.s
	case kindList, kindTuple, kindSet:
		if len(v.elems) != len(o.elems) {
			return false
		}
		for i := range v.elems {
			if !v.elems[i].Equal(o.elems[i]) {
				return false
			}
		}
		return true
	case kindMap:
		if len(v.pairs) != len(o.pairs) {
			return false
		}
		for i := range v.pairs {
			if !v.pairs[i].key.Equal(o.pairs[i].key) || !v.pairs[i].val.Equal(o.pairs[i].val) {
				return false
			}
		}
		return true
	case kindRecord:
		if len(v.rec) != len(o.rec) {
			return false
		}
		for k, fv := range v.rec {
			ov, ok := o.rec[k]
			if !ok || !fv.Equal(ov) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func (v Value) String() string {
	switch v.kind {
	case kindInt:
		if v.i == nil {
			return "<invalid int>"
		}
		return v.i.String()
	case kindBool:
		return strconv.FormatBool(v.b)
	case kindString:
		return strconv.Quote(v.s)
	case kindList:
		return formatSeq("[", v.elems, "]")
	case kindTuple:
		return formatSeq("(", v.elems, ")")
	case kindSet:
		return formatSeq("{", v.elems, "}")
	case kindMap:
		parts := make([]string, len(v.pairs))
		for i, p := range v.pairs {
			parts[i] = p.key.String() + ": " + p.val.String()
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case kindRecord:
		keys := make([]string, 0, len(v.rec))
		for k := range v.rec {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, len(keys))
		for i, k := range keys {
			parts[i] = strconv.Quote(k) + ": " + v.rec[k].String()
		}
		return "{" + strings.Join(parts, ", ") + "}"
	default:
		return "<invalid>"
	}
}

func formatSeq(open string, elems []Value, close string) string {
	parts := make([]string, len(elems))
	for i, e := range elems {
		parts[i] = e.String()
	}
	return open + strings.Join(parts, ", ") + close
}

// Field reports a record field. ok is false when v is not a record or the
// field is absent.
func (v Value) Field(name string) (Value, bool) {
	if v.kind != kindRecord {
		return Value{}, false
	}
	fv, ok := v.rec[name]
	if !ok {
		return Value{}, false
	}
	return copyValue(fv), true
}

func (v Value) cmp(o Value) int {
	if v.kind != o.kind {
		return int(v.kind) - int(o.kind)
	}
	switch v.kind {
	case kindInt:
		return v.i.Cmp(o.i)
	case kindBool:
		if v.b == o.b {
			return 0
		}
		if !v.b {
			return -1
		}
		return 1
	case kindString:
		return strings.Compare(v.s, o.s)
	case kindList, kindTuple, kindSet:
		return cmpSlice(v.elems, o.elems)
	case kindMap:
		n := min(len(v.pairs), len(o.pairs))
		for i := range n {
			if c := v.pairs[i].key.cmp(o.pairs[i].key); c != 0 {
				return c
			}
			if c := v.pairs[i].val.cmp(o.pairs[i].val); c != 0 {
				return c
			}
		}
		return len(v.pairs) - len(o.pairs)
	case kindRecord:
		vk, okk := recordKeys(v.rec), recordKeys(o.rec)
		n := min(len(vk), len(okk))
		for i := range n {
			if c := strings.Compare(vk[i], okk[i]); c != 0 {
				return c
			}
			if c := v.rec[vk[i]].cmp(o.rec[okk[i]]); c != 0 {
				return c
			}
		}
		return len(vk) - len(okk)
	default:
		return 0
	}
}

func cmpSlice(a, b []Value) int {
	n := min(len(a), len(b))
	for i := range n {
		if c := a[i].cmp(b[i]); c != 0 {
			return c
		}
	}
	return len(a) - len(b)
}

func recordKeys(rec map[string]Value) []string {
	keys := make([]string, 0, len(rec))
	for k := range rec {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func copyValue(v Value) Value {
	if v.kind == kindInt && v.i != nil {
		v.i = new(big.Int).Set(v.i)
	}
	return v
}

// UnmarshalJSON decodes one ITF value. Integers stay exact. Lists, tuples,
// sets, maps, and records stay distinct. A map that binds one key to two
// different values is an error.
func (v *Value) UnmarshalJSON(data []byte) error {
	raw, err := parseJSON(data)
	if err != nil {
		return err
	}
	parsed, err := parseValue(raw)
	if err != nil {
		return err
	}
	*v = parsed
	return nil
}

// MarshalJSON encodes v as canonical tagged ITF. Integers are always
// {"#bigint":"<decimal>"}, including values that fit in a JSON number.
func (v Value) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	if err := writeITF(&buf, v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func canonicalSet(elems []Value) []Value {
	if len(elems) == 0 {
		return nil
	}
	sorted := append([]Value(nil), elems...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].cmp(sorted[j]) < 0 })
	out := make([]Value, 0, len(sorted))
	for _, e := range sorted {
		if len(out) > 0 && out[len(out)-1].cmp(e) == 0 {
			continue
		}
		out = append(out, e)
	}
	return out
}

func canonicalMap(pairs []pair) ([]pair, error) {
	if len(pairs) == 0 {
		return nil, nil
	}
	sorted := append([]pair(nil), pairs...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].key.cmp(sorted[j].key) < 0 })
	out := make([]pair, 0, len(sorted))
	for _, p := range sorted {
		if n := len(out); n > 0 && out[n-1].key.cmp(p.key) == 0 {
			if !out[n-1].val.Equal(p.val) {
				return nil, fmt.Errorf("%w: #map key %s has conflicting values %s and %s", ErrUnsupportedType, p.key, out[n-1].val, p.val)
			}
			continue
		}
		out = append(out, p)
	}
	return out, nil
}

func writeITF(buf *bytes.Buffer, v Value) error {
	switch v.kind {
	case kindInt:
		if v.i == nil {
			return fmt.Errorf("quintconnect: invalid integer")
		}
		quoted, err := json.Marshal(v.i.String())
		if err != nil {
			return err
		}
		buf.WriteString(`{"#bigint":`)
		buf.Write(quoted)
		buf.WriteByte('}')
		return nil
	case kindBool:
		if v.b {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
		return nil
	case kindString:
		quoted, err := json.Marshal(v.s)
		if err != nil {
			return err
		}
		buf.Write(quoted)
		return nil
	case kindList:
		return writeArray(buf, v.elems)
	case kindTuple:
		return writeTagged(buf, "#tup", v.elems)
	case kindSet:
		return writeTagged(buf, "#set", canonicalSet(v.elems))
	case kindMap:
		canon, err := canonicalMap(v.pairs)
		if err != nil {
			return err
		}
		buf.WriteString(`{"#map":[`)
		for i, p := range canon {
			if i > 0 {
				buf.WriteByte(',')
			}
			buf.WriteByte('[')
			if err := writeITF(buf, p.key); err != nil {
				return err
			}
			buf.WriteByte(',')
			if err := writeITF(buf, p.val); err != nil {
				return err
			}
			buf.WriteByte(']')
		}
		buf.WriteString(`]}`)
		return nil
	case kindRecord:
		keys := recordKeys(v.rec)
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			quoted, err := json.Marshal(k)
			if err != nil {
				return err
			}
			buf.Write(quoted)
			buf.WriteByte(':')
			if err := writeITF(buf, v.rec[k]); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
		return nil
	default:
		return fmt.Errorf("quintconnect: invalid value")
	}
}

func writeTagged(buf *bytes.Buffer, tag string, elems []Value) error {
	buf.WriteString(`{"`)
	buf.WriteString(tag)
	buf.WriteString(`":`)
	if err := writeArray(buf, elems); err != nil {
		return err
	}
	buf.WriteByte('}')
	return nil
}

func writeArray(buf *bytes.Buffer, elems []Value) error {
	buf.WriteByte('[')
	for i, e := range elems {
		if i > 0 {
			buf.WriteByte(',')
		}
		if err := writeITF(buf, e); err != nil {
			return err
		}
	}
	buf.WriteByte(']')
	return nil
}
