package quintconnect

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"math/rand/v2"
	"strings"
	"testing"
)

func TestDecoderParityCorpus(t *testing.T) {
	cases := []string{
		`0`, `-0`, `1`, `-1`, `00`, `-00`, `01`, `-01`,
		`+1`, `1.0`, `1.5`, `1e2`, `1E+2`, `1e-1`, `1.`, `.1`,
		`9007199254740993`, `-9007199254740993`,
		`9223372036854775807`, `-9223372036854775808`,
		`9223372036854775808`, `-9223372036854775809`,
		`"0"`, `""`, `"a\"b\\c"`, `"a\/b"`, `"caf\u00e9"`,
		`"\uD83D\uDE00"`, `"\uD83D"`, `"\uDE00"`, `"\u0000"`,
		"\"\xff\"", "\"caf\xc3\xa9\"",
		`"\u12"`, "\"\x01\"", `"a\'b"`,
		`true`, `false`, `null`, `[]`, `{}`,
		`{"a":1}`, `{"a":1,"a":2}`, `{"a":1,"b":2,"a":3}`,
		`{"#bigint":"1","#bigint":"2"}`,
		`{"a":1,"\u0061":2}`,
		`{"#bigint":"0"}`, `{"#bigint":"-0"}`, `{"#bigint":"01"}`,
		`{"#bigint":1}`, `{"#bigint":1.5}`, `{"#bigint":"1.5"}`,
		`{"#bigint":"-"}`, `{"#tup":[]}`, `{"#tup":[1,true]}`,
		`{"#tup":1.5}`, `{"#set":[2,1,2]}`, `{"#set":[{"#bigint":"2"},{"#bigint":"1"}]}`,
		`{"#map":[]}`,
		`{"#map":[[1,true],[2,false]]}`,
		`{"#map":[[{"#bigint":"1"},true],[{"#bigint":"1"},false]]}`,
		`{"#map":[[{"#bigint":"1"},true],[{"#bigint":"1"},true]]}`,
		`{"#map":[1.5]}`, `{"#map":[[1.5,true]]}`, `{"#map":1}`,
		`{"#unserializable":1.5}`, `{"#unserializable":{"#nope":1}}`,
		`{"#nope":1}`, `{"#bigint":"1","a":2}`,
		`{"#meta":1.5}`, `{"#meta":null}`, `{"#meta":{"#nope":1.5},"a":1}`,
		`{"#meta":1,"#bigint":"1"}`, `{"#bigint":"1","#meta":2}`,
		`{"#meta":1,"#meta":{"x":1.5}}`,
		`{"a":1}  `, `{"a":1}{"b":2}`, `{"a":1}]`,
		`  1`, ``, `   `, "\v", "\xef\xbb\xbf{}",
		`{"states":[1.5]}`,
	}
	for _, s := range cases {
		t.Run(s, func(t *testing.T) {
			checkOneParity(t, s)
		})
	}
}

func TestDecoderEscapeDepthParity(t *testing.T) {
	var b strings.Builder
	b.WriteByte('"')
	for range 256 {
		b.WriteString(`\n\t\u00e9\uD83D\uDE00\uD800`)
	}
	b.WriteByte('"')
	checkOneParity(t, b.String())

	nested := strings.Repeat(`[`, 32) + `"\uD83D\uDE00\"\\"` + strings.Repeat(`]`, 32)
	checkOneParity(t, nested)
}

func TestDecoderDepthParity(t *testing.T) {
	for _, n := range []int{1, 2, 8, 10000} {
		s := strings.Repeat("[", n) + strings.Repeat("]", n)
		checkOneParity(t, s)
	}
	over := strings.Repeat("[", 10001) + strings.Repeat("]", 10001)
	if _, err := parseOne([]byte(over)); err == nil {
		t.Fatal("depth 10001 accepted")
	}
	if err := refSyntax([]byte(over)); err == nil {
		t.Fatal("encoding/json accepted depth 10001")
	}
	obj := strings.Repeat(`{"a":`, 64) + `1` + strings.Repeat(`}`, 64)
	checkOneParity(t, obj)
}

func TestDecoderRandomParity(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for range 200 {
		s := genJSON(rng, 0)
		if rng.IntN(5) == 0 {
			s = injectDuplicate(s)
		}
		checkOneParity(t, s)
	}
}

func TestTraceParity(t *testing.T) {
	cases := []string{
		`{"states":[{"a":1}]}`,
		`{"#meta":1.5,"vars":[1.5],"states":[{"count":{"#bigint":"0"}}]}`,
		`{"states":null}`,
		`{"states":[]}`,
		`{"states":{}}`,
		`[]`,
		`{"states":[1]}`,
		`{"states":[{"#bigint":"1"}]}`,
		`{"extra":1.5,"states":[{"ok":true}]}`,
		`{"states":[{"extra":1.5}]}`,
		`{"states":[{"a":1}],"states":[{"b":2}]}`,
		`{"states":[{"a":1}],"states":null}`,
		`{"#meta":{"#nope":1},"states":[{"n":0}]}`,
	}
	for _, s := range cases {
		t.Run(s, func(t *testing.T) {
			checkTraceParity(t, s)
		})
	}
}

func TestInlineIntegerExact(t *testing.T) {
	small := Int64(-9223372036854775808)
	if got, err := small.AsInt64(); err != nil || got != -9223372036854775808 {
		t.Fatalf("min int64 = %d %v", got, err)
	}
	raw, err := small.MarshalJSON()
	if err != nil || string(raw) != `{"#bigint":"-9223372036854775808"}` {
		t.Fatalf("marshal min = %s %v", raw, err)
	}
	bigLit := "9223372036854775808"
	n, ok := new(big.Int).SetString(bigLit, 10)
	if !ok {
		t.Fatal("literal")
	}
	var parsed Value
	if err := parsed.UnmarshalJSON([]byte(bigLit)); err != nil {
		t.Fatal(err)
	}
	if !parsed.Equal(Integer(n)) || parsed.Equal(Int64(9223372036854775807)) {
		t.Fatalf("big = %s", parsed)
	}
	if _, err := parsed.AsInt64(); err == nil {
		t.Fatal("oversized integer fit in int64")
	}
	copied, ok := parsed.AsInteger()
	if !ok || copied.Cmp(n) != 0 || copied == n {
		t.Fatal("AsInteger did not return an independent copy")
	}
	copied.Add(copied, big.NewInt(1))
	if !parsed.Equal(Integer(n)) {
		t.Fatal("AsInteger aliased the stored integer")
	}
}

func checkOneParity(t *testing.T, s string) {
	t.Helper()
	refAny, refErr := refParseJSON([]byte(s))
	got, gotErr := parseOne([]byte(s))
	if refErr != nil {
		if gotErr == nil {
			t.Fatalf("accepted JSON encoding/json rejected (%v)", refErr)
		}
		return
	}
	want, wantErr := refValue(refAny)
	if (wantErr == nil) != (gotErr == nil) || !sameClass(wantErr, gotErr) {
		t.Fatalf("ref err %v got err %v", wantErr, gotErr)
	}
	if wantErr != nil {
		return
	}
	if !got.Equal(want) {
		t.Fatalf("got %s want %s", got, want)
	}
	gb, err := got.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	wb, err := want.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if string(gb) != string(wb) {
		t.Fatalf("marshal %s vs %s", gb, wb)
	}
}

func checkTraceParity(t *testing.T, s string) {
	t.Helper()
	want, wantErr := refTrace([]byte(s))
	got, gotErr := parseTrace([]byte(s))
	if refSyntax([]byte(s)) != nil {
		if gotErr == nil {
			t.Fatal("accepted malformed JSON")
		}
		return
	}
	if (wantErr == nil) != (gotErr == nil) || !sameClass(wantErr, gotErr) {
		t.Fatalf("ref %v got %v", wantErr, gotErr)
	}
	if wantErr != nil {
		return
	}
	if len(got) != len(want) {
		t.Fatalf("len %d vs %d", len(got), len(want))
	}
	for i := range got {
		if !got[i].Equal(want[i]) {
			t.Fatalf("state %d %s vs %s", i, got[i], want[i])
		}
	}
}

func sameClass(a, b error) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	for _, s := range []error{ErrUnsupportedType, ErrMissingField, ErrEmptyCorpus, ErrAnonymousAction} {
		if errors.Is(a, s) || errors.Is(b, s) {
			return errors.Is(a, s) && errors.Is(b, s)
		}
	}
	return true
}

func refSyntax(data []byte) error {
	_, err := refParseJSON(data)
	return err
}

func refParseJSON(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("quintconnect: trailing JSON value")
		}
		return nil, err
	}
	return v, nil
}

func refTrace(data []byte) ([]Value, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, fmt.Errorf("%w: empty input", ErrEmptyCorpus)
	}
	raw, err := refParseJSON(data)
	if err != nil {
		return nil, err
	}
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%w: trace", ErrMissingField)
	}
	statesRaw, ok := obj["states"]
	if !ok || statesRaw == nil {
		return nil, fmt.Errorf("%w: states", ErrMissingField)
	}
	arr, ok := statesRaw.([]any)
	if !ok {
		return nil, fmt.Errorf("%w: states", ErrMissingField)
	}
	if len(arr) == 0 {
		return nil, fmt.Errorf("%w: trace has no states", ErrEmptyCorpus)
	}
	states := make([]Value, len(arr))
	for i, s := range arr {
		v, err := refValue(s)
		if err != nil {
			return nil, err
		}
		if v.kind != kindRecord {
			return nil, fmt.Errorf("%w: state %d", ErrMissingField, i)
		}
		states[i] = v
	}
	return states, nil
}

func refValue(raw any) (Value, error) {
	switch x := raw.(type) {
	case bool:
		return Value{kind: kindBool, b: x}, nil
	case string:
		return Value{kind: kindString, s: x}, nil
	case json.Number:
		if !isIntegerLiteral(string(x)) {
			return Value{}, fmt.Errorf("%w: JSON number %s", ErrUnsupportedType, x)
		}
		return intFromLiteral(string(x))
	case []any:
		elems := make([]Value, len(x))
		for i, e := range x {
			v, err := refValue(e)
			if err != nil {
				return Value{}, err
			}
			elems[i] = v
		}
		return Value{kind: kindList, elems: elems}, nil
	case map[string]any:
		return refObject(x)
	case nil:
		return Value{}, fmt.Errorf("%w: null", ErrUnsupportedType)
	default:
		return Value{}, fmt.Errorf("%w: %T", ErrUnsupportedType, raw)
	}
}

func refObject(obj map[string]any) (Value, error) {
	if len(obj) == 1 {
		for k, raw := range obj {
			switch k {
			case "#bigint", "#tup", "#set", "#map", "#unserializable":
				return refTagged(k, raw)
			}
		}
	}
	for k := range obj {
		if strings.HasPrefix(k, "#") && k != "#meta" {
			return Value{}, fmt.Errorf("%w: %s", ErrUnsupportedType, k)
		}
	}
	var fields []field
	for k, raw := range obj {
		if k == "#meta" {
			continue
		}
		v, err := refValue(raw)
		if err != nil {
			return Value{}, err
		}
		fields = append(fields, field{name: k, val: v})
	}
	return Value{kind: kindRecord, fields: fields}, nil
}

func refTagged(tag string, raw any) (Value, error) {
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
		elems, err := refArray(raw)
		if err != nil {
			return Value{}, err
		}
		return Value{kind: kindTuple, elems: elems}, nil
	case "#set":
		elems, err := refArray(raw)
		if err != nil {
			return Value{}, err
		}
		return Value{kind: kindSet, elems: canonicalSet(elems)}, nil
	case "#map":
		return refMap(raw)
	default:
		return Value{}, fmt.Errorf("%w: %s", ErrUnsupportedType, tag)
	}
}

func refArray(raw any) ([]Value, error) {
	arr, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("%w: expected array", ErrUnsupportedType)
	}
	elems := make([]Value, len(arr))
	for i, e := range arr {
		v, err := refValue(e)
		if err != nil {
			return nil, err
		}
		elems[i] = v
	}
	return elems, nil
}

func refMap(raw any) (Value, error) {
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
		k, err := refValue(entry[0])
		if err != nil {
			return Value{}, err
		}
		v, err := refValue(entry[1])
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

func genJSON(rng *rand.Rand, depth int) string {
	if depth > 3 || rng.IntN(5) == 0 {
		switch rng.IntN(6) {
		case 0:
			return "true"
		case 1:
			return "false"
		case 2:
			return "null"
		case 3:
			return strconvQuote(rng)
		case 4:
			return randNumber(rng)
		default:
			return `"` + strings.Repeat(`\n`, rng.IntN(8)) + `"`
		}
	}
	if rng.IntN(2) == 0 {
		n := rng.IntN(3)
		var b strings.Builder
		b.WriteByte('[')
		for i := range n {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(genJSON(rng, depth+1))
		}
		b.WriteByte(']')
		return b.String()
	}
	n := rng.IntN(3)
	var b strings.Builder
	b.WriteByte('{')
	for i := range n {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconvQuote(rng))
		b.WriteByte(':')
		b.WriteString(genJSON(rng, depth+1))
	}
	b.WriteByte('}')
	return b.String()
}

func injectDuplicate(s string) string {
	if len(s) < 2 || s[0] != '{' || s[len(s)-1] != '}' || s == "{}" {
		return s
	}
	inner := s[1 : len(s)-1]
	comma := strings.IndexByte(inner, ',')
	field := inner
	if comma > 0 {
		field = inner[:comma]
	}
	if !strings.Contains(field, ":") {
		return s
	}
	return "{" + field + "," + field + "," + inner + "}"
}

func strconvQuote(rng *rand.Rand) string {
	choices := []string{`""`, `"a"`, `"a\"b"`, `"caf\u00e9"`, `"\uD83D\uDE00"`}
	return choices[rng.IntN(len(choices))]
}

func randNumber(rng *rand.Rand) string {
	choices := []string{"0", "-0", "2", "1.5", "1e2", "9007199254740993", "9223372036854775808"}
	return choices[rng.IntN(len(choices))]
}
