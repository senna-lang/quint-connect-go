package quintconnect

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"strings"
)

func parseJSON(data []byte) (any, error) {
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

func parseTrace(data []byte) ([]Value, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, fmt.Errorf("%w: empty input", ErrEmptyCorpus)
	}
	raw, err := parseJSON(data)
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
		v, err := parseValue(s)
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

func parseValue(raw any) (Value, error) {
	switch x := raw.(type) {
	case bool:
		return Value{kind: kindBool, b: x}, nil
	case string:
		return Value{kind: kindString, s: x}, nil
	case json.Number:
		return parseNumber(string(x))
	case []any:
		elems, err := parseElems(x)
		if err != nil {
			return Value{}, err
		}
		return Value{kind: kindList, elems: elems}, nil
	case map[string]any:
		return parseObject(x)
	case nil:
		return Value{}, fmt.Errorf("%w: null", ErrUnsupportedType)
	default:
		return Value{}, fmt.Errorf("%w: %T", ErrUnsupportedType, raw)
	}
}

func parseNumber(lit string) (Value, error) {
	if !isIntegerLiteral(lit) {
		return Value{}, fmt.Errorf("%w: JSON number %s", ErrUnsupportedType, lit)
	}
	i, ok := new(big.Int).SetString(lit, 10)
	if !ok {
		return Value{}, fmt.Errorf("%w: JSON number %s", ErrUnsupportedType, lit)
	}
	return Value{kind: kindInt, i: i}, nil
}

func isIntegerLiteral(s string) bool {
	if s == "" || s == "-" {
		return false
	}
	if s[0] == '-' {
		s = s[1:]
	}
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func parseObject(obj map[string]any) (Value, error) {
	if len(obj) == 1 {
		for k, raw := range obj {
			switch k {
			case "#bigint", "#tup", "#set", "#map", "#unserializable":
				return parseTagged(k, raw)
			}
		}
	}
	for k := range obj {
		if strings.HasPrefix(k, "#") && k != "#meta" {
			return Value{}, fmt.Errorf("%w: %s", ErrUnsupportedType, k)
		}
	}
	rec := make(map[string]Value, len(obj))
	for k, raw := range obj {
		if k == "#meta" {
			continue
		}
		v, err := parseValue(raw)
		if err != nil {
			return Value{}, err
		}
		rec[k] = v
	}
	return Value{kind: kindRecord, rec: rec}, nil
}

func parseTagged(tag string, raw any) (Value, error) {
	switch tag {
	case "#unserializable":
		return Value{}, fmt.Errorf("%w: #unserializable", ErrUnsupportedType)
	case "#bigint":
		s, ok := raw.(string)
		if !ok || !isIntegerLiteral(s) {
			return Value{}, fmt.Errorf("%w: #bigint", ErrUnsupportedType)
		}
		i, ok := new(big.Int).SetString(s, 10)
		if !ok {
			return Value{}, fmt.Errorf("%w: #bigint", ErrUnsupportedType)
		}
		return Value{kind: kindInt, i: i}, nil
	case "#tup":
		elems, err := parseArray(raw)
		if err != nil {
			return Value{}, err
		}
		return Value{kind: kindTuple, elems: elems}, nil
	case "#set":
		elems, err := parseArray(raw)
		if err != nil {
			return Value{}, err
		}
		return Value{kind: kindSet, elems: canonicalSet(elems)}, nil
	case "#map":
		return parseMap(raw)
	default:
		return Value{}, fmt.Errorf("%w: %s", ErrUnsupportedType, tag)
	}
}

func parseArray(raw any) ([]Value, error) {
	arr, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("%w: expected array", ErrUnsupportedType)
	}
	return parseElems(arr)
}

func parseElems(arr []any) ([]Value, error) {
	elems := make([]Value, len(arr))
	for i, e := range arr {
		v, err := parseValue(e)
		if err != nil {
			return nil, err
		}
		elems[i] = v
	}
	return elems, nil
}

func parseMap(raw any) (Value, error) {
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
		k, err := parseValue(entry[0])
		if err != nil {
			return Value{}, err
		}
		v, err := parseValue(entry[1])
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
