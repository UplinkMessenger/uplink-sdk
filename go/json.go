package uplink

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Obj is a JSON object that keeps its keys in order, as a signature over its JSON needs: written as it is held, and
// read (by [ParseJSON]) in the order it was written. Go's own encoding sorts a map's keys, escapes <, > and &, and
// U+2028 and U+2029, where the app and the other libraries don't; this writes exactly what they write.
type Obj []Field

// Field is one of an [Obj]'s keys and its value.
type Field struct {
	Key   string
	Value any
}

// Get answers the value under key, or nil.
func (o Obj) Get(key string) any {
	for _, f := range o {
		if f.Key == key {
			return f.Value
		}
	}
	return nil
}

// Has answers whether key is in it.
func (o Obj) Has(key string) bool {
	for _, f := range o {
		if f.Key == key {
			return true
		}
	}
	return false
}

// Set puts value under key: in its place where key is held, at the end where it isn't.
func (o *Obj) Set(key string, value any) {
	for i, f := range *o {
		if f.Key == key {
			(*o)[i].Value = value
			return
		}
	}
	*o = append(*o, Field{key, value})
}

// Str answers the string under key, and whether there was one.
func (o Obj) Str(key string) (string, bool) {
	s, ok := o.Get(key).(string)
	return s, ok
}

// Count answers the whole number of zero or more under key, and whether there was one. A number is whole only where it
// is written as one: 1.0, 1e0 and -0 are not (PROTOCOL.md, Numbers).
func (o Obj) Count(key string) (uint64, bool) {
	return asCount(o.Get(key))
}

// Int answers the whole number under key, and whether there was one; whole as [Obj.Count] says.
func (o Obj) Int(key string) (int64, bool) {
	return asInt(o.Get(key))
}

// MarshalJSON writes it in order, as [JSON] does.
func (o Obj) MarshalJSON() ([]byte, error) {
	return JSON(o), nil
}

func asInt(v any) (int64, bool) {
	switch n := v.(type) {
	case json.Number:
		i, err := strconv.ParseInt(string(n), 10, 64)
		return i, err == nil && n != "-0"
	case int64:
		return n, true
	case int:
		return int64(n), true
	case uint64:
		return int64(n), n <= 1<<63-1
	}
	return 0, false
}

func asCount(v any) (uint64, bool) {
	switch n := v.(type) {
	case json.Number:
		i, err := strconv.ParseUint(string(n), 10, 64)
		return i, err == nil
	case uint64:
		return n, true
	case int64:
		return uint64(n), n >= 0
	case int:
		return uint64(n), n >= 0
	}
	return 0, false
}

// JSON writes v as the app writes JSON: an [Obj] in its order, a map's keys sorted, strings with only quotes,
// backslashes and control characters escaped.
func JSON(v any) []byte {
	var b bytes.Buffer
	writeJSON(&b, v)
	return b.Bytes()
}

func writeJSON(b *bytes.Buffer, v any) {
	switch x := v.(type) {
	case nil:
		b.WriteString("null")
	case Obj:
		b.WriteByte('{')
		first := true
		for _, f := range x {
			if !first {
				b.WriteByte(',')
			}
			first = false
			writeString(b, f.Key)
			b.WriteByte(':')
			writeJSON(b, f.Value)
		}
		b.WriteByte('}')
	case map[string]string:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			writeString(b, k)
			b.WriteByte(':')
			writeString(b, x[k])
		}
		b.WriteByte('}')
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			writeString(b, k)
			b.WriteByte(':')
			writeJSON(b, x[k])
		}
		b.WriteByte('}')
	case []any:
		b.WriteByte('[')
		for i, e := range x {
			if i > 0 {
				b.WriteByte(',')
			}
			writeJSON(b, e)
		}
		b.WriteByte(']')
	case []string:
		b.WriteByte('[')
		for i, e := range x {
			if i > 0 {
				b.WriteByte(',')
			}
			writeString(b, e)
		}
		b.WriteByte(']')
	case []Obj:
		b.WriteByte('[')
		for i, e := range x {
			if i > 0 {
				b.WriteByte(',')
			}
			writeJSON(b, e)
		}
		b.WriteByte(']')
	case string:
		writeString(b, x)
	case *string:
		if x == nil {
			b.WriteString("null")
		} else {
			writeString(b, *x)
		}
	case bool:
		b.WriteString(strconv.FormatBool(x))
	case json.Number:
		b.WriteString(string(x))
	case int:
		b.WriteString(strconv.Itoa(x))
	case int64:
		b.WriteString(strconv.FormatInt(x, 10))
	case uint64:
		b.WriteString(strconv.FormatUint(x, 10))
	case uint32:
		b.WriteString(strconv.FormatUint(uint64(x), 10))
	case float64:
		if x == float64(int64(x)) {
			b.WriteString(strconv.FormatInt(int64(x), 10))
		} else {
			b.WriteString(strconv.FormatFloat(x, 'g', -1, 64))
		}
	default:
		// Anything else, as Go writes it, then read back and written in this form.
		raw, err := json.Marshal(x)
		if err != nil {
			b.WriteString("null")
			return
		}
		parsed, err := ParseJSON(raw)
		if err != nil {
			b.WriteString("null")
			return
		}
		writeJSON(b, parsed)
	}
}

const hexDigits = "0123456789abcdef"

func writeString(b *bytes.Buffer, s string) {
	b.WriteByte('"')
	for i := 0; i < len(s); {
		c := s[i]
		if c < utf8.RuneSelf {
			switch {
			case c == '"':
				b.WriteString(`\"`)
			case c == '\\':
				b.WriteString(`\\`)
			case c == '\b':
				b.WriteString(`\b`)
			case c == '\f':
				b.WriteString(`\f`)
			case c == '\n':
				b.WriteString(`\n`)
			case c == '\r':
				b.WriteString(`\r`)
			case c == '\t':
				b.WriteString(`\t`)
			case c < 0x20:
				b.WriteString(`\u00`)
				b.WriteByte(hexDigits[c>>4])
				b.WriteByte(hexDigits[c&0xf])
			default:
				b.WriteByte(c)
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			b.WriteString(`\ufffd`)
		} else {
			b.WriteString(s[i : i+size])
		}
		i += size
	}
	b.WriteByte('"')
}

// ParseJSON reads JSON keeping every object's keys in order ([Obj]), numbers as written ([json.Number]), arrays as
// []any. It refuses what isn't UTF-8, a string with half a surrogate pair, anything after the
// JSON, and objects and arrays more than 64 deep.
func ParseJSON(data []byte) (any, error) {
	if !utf8.Valid(data) {
		return nil, errors.New("JSON that is not UTF-8")
	}
	if halfPair(data) {
		return nil, errors.New("JSON with half a surrogate pair")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	v, err := readValue(d, 1)
	if err != nil {
		return nil, err
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, fmt.Errorf("more after the JSON")
	}
	return v, nil
}

// halfPair says whether a \u escape in data is half of a surrogate pair without its other half, which Go's own reader
// takes for U+FFFD. An escape that isn't one is left for that reader to refuse.
func halfPair(data []byte) bool {
	unit := func(i int) (uint64, bool) {
		if i+6 > len(data) || data[i] != '\\' || data[i+1] != 'u' {
			return 0, false
		}
		n, err := strconv.ParseUint(string(data[i+2:i+6]), 16, 16)
		return n, err == nil
	}
	for i := 0; i < len(data); i++ {
		if data[i] != '\\' {
			continue
		}
		n, ok := unit(i)
		switch {
		case !ok:
			i++ // past what is escaped, a backslash among them
		case n >= 0xDC00 && n <= 0xDFFF:
			return true
		case n >= 0xD800 && n <= 0xDBFF:
			if low, ok := unit(i + 6); !ok || low < 0xDC00 || low > 0xDFFF {
				return true
			}
			i += 11
		default:
			i += 5
		}
	}
	return false
}

// The most objects and arrays inside one another, the outermost among them.
const depthMost = 64

// The most in a message, its own object among them: fewer, so that one in a history never makes the history too deep to
// read.
const messageDepthMost = 48

// depthOf answers how many objects and arrays deep v, as [ParseJSON] reads it, goes.
func depthOf(v any) int {
	deepest := 0
	switch x := v.(type) {
	case Obj:
		for _, f := range x {
			deepest = max(deepest, depthOf(f.Value))
		}
	case []any:
		for _, e := range x {
			deepest = max(deepest, depthOf(e))
		}
	default:
		return 0
	}
	return deepest + 1
}

// readValue reads one value; an object or array in it is the depth-th from the outside.
func readValue(d *json.Decoder, depth int) (any, error) {
	t, err := d.Token()
	if err != nil {
		return nil, err
	}
	switch x := t.(type) {
	case json.Delim:
		if depth > depthMost {
			return nil, fmt.Errorf("JSON more than %d deep", depthMost)
		}
		switch x {
		case '{':
			o := Obj{}
			for d.More() {
				k, err := d.Token()
				if err != nil {
					return nil, err
				}
				key, ok := k.(string)
				if !ok {
					return nil, fmt.Errorf("a key that is not a string")
				}
				v, err := readValue(d, depth+1)
				if err != nil {
					return nil, err
				}
				o.Set(key, v)
			}
			if _, err := d.Token(); err != nil {
				return nil, err
			}
			return o, nil
		case '[':
			a := []any{}
			for d.More() {
				v, err := readValue(d, depth+1)
				if err != nil {
					return nil, err
				}
				a = append(a, v)
			}
			if _, err := d.Token(); err != nil {
				return nil, err
			}
			return a, nil
		}
		return nil, fmt.Errorf("unexpected %v", x)
	case json.Number:
		// Too large for a double: the other libraries can't hold it, so it is not JSON here either.
		if _, err := strconv.ParseFloat(string(x), 64); err != nil {
			return nil, fmt.Errorf("a number too large: %w", err)
		}
		return x, nil
	default:
		return x, nil
	}
}

// sameEverywhere says whether every library writes v, as [ParseJSON] reads it, again as it came, so that a signature
// over it checks out in all of them: whole numbers of [TimeMost] at most either way, and no key that is itself a whole
// number (JavaScript puts those first).
func sameEverywhere(v any) bool {
	switch x := v.(type) {
	case nil, bool, string:
		return true
	case json.Number:
		n, err := strconv.ParseInt(string(x), 10, 64)
		return err == nil && x != "-0" && n >= -TimeMost && n <= TimeMost
	case []any:
		return !slices.ContainsFunc(x, func(e any) bool { return !sameEverywhere(e) })
	case Obj:
		return !slices.ContainsFunc(x, func(f Field) bool { return isIndex(f.Key) || !sameEverywhere(f.Value) })
	}
	return false
}

// isIndex says whether a key is a whole number as JavaScript counts them: digits, none of them a needless 0 in front.
func isIndex(k string) bool {
	if k == "" || (k[0] == '0' && k != "0") {
		return false
	}
	return strings.Trim(k, "0123456789") == ""
}
