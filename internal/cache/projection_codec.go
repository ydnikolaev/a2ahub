package cache

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"
)

// The projection codec. encoding/gob and encoding/json were the first
// candidates and cannot be used: both turn an empty slice or map into nil
// (readers test `== nil`, and the equality gate compares with DeepEqual),
// neither reaches foldedArtifact's unexported fields, and gob refuses a
// decoded `any` without registration. The format below is a small,
// reflection-driven binary one over a CLOSED set of kinds, so a type it does
// not know is an encode error (the projection is not written) rather than a
// silently dropped value.
//
// Representation rules that make decode(encode(x)) DeepEqual to x:
//
//   - nil and empty are distinct for every slice and map (a flag byte).
//   - a map reached twice is written once and referenced thereafter. This is
//     not an optimisation: buildIndex assigns ONE EventEvidence / EventAt /
//     EventNotes / ... map to every artifact, so a per-artifact copy would
//     write them once per artifact (hundreds of times) and decode them as
//     hundreds of distinct maps.
//   - time.Time is its instant plus where it lives: UTC, the process's Local,
//     or a fixed zone (name and offset). time.Parse yields exactly those three
//     shapes, and DeepEqual compares the *Location, so formatting to a string
//     and reparsing would not do (a Local zone at offset 0 formats as "Z" and
//     reparses as UTC).
//   - `any` (envelope `to`, straight from yaml) is a tagged union over what
//     yaml produces.

var (
	timeType           = reflect.TypeOf(time.Time{})
	foldedArtifactType = reflect.TypeOf(foldedArtifact{})
	skippedFileType    = reflect.TypeOf(SkippedFile{})
)

var projectionMagic = [4]byte{'A', '2', 'A', 'P'}

type penc struct {
	buf  []byte
	maps map[uintptr]uint64
}

func (e *penc) uvarint(u uint64) { e.buf = binary.AppendUvarint(e.buf, u) }
func (e *penc) varint(i int64)   { e.buf = binary.AppendVarint(e.buf, i) }
func (e *penc) byte1(b byte)     { e.buf = append(e.buf, b) }
func (e *penc) str(s string)     { e.uvarint(uint64(len(s))); e.buf = append(e.buf, s...) }

// length writes a reflect Len(), which is never negative; the guard says so
// in a form the overflow lint can read.
func (e *penc) length(n int) {
	if n < 0 {
		n = 0
	}
	e.uvarint(uint64(n))
}
func (e *penc) bool1(b bool) {
	if b {
		e.byte1(1)
	} else {
		e.byte1(0)
	}
}

func (e *penc) value(v reflect.Value) error {
	switch v.Kind() {
	case reflect.Bool:
		e.bool1(v.Bool())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		e.varint(v.Int())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		e.uvarint(v.Uint())
	case reflect.String:
		e.str(v.String())
	case reflect.Slice:
		if v.IsNil() {
			e.byte1(0)
			return nil
		}
		e.byte1(1)
		e.length(v.Len())
		if v.Type().Elem().Kind() == reflect.Uint8 {
			e.buf = append(e.buf, v.Bytes()...)
			return nil
		}
		for i := 0; i < v.Len(); i++ {
			if err := e.value(v.Index(i)); err != nil {
				return err
			}
		}
	case reflect.Map:
		return e.mapValue(v)
	case reflect.Struct:
		if v.Type() == timeType {
			return e.timeValue(v.Interface().(time.Time))
		}
		for i := 0; i < v.NumField(); i++ {
			if !v.Type().Field(i).IsExported() {
				return fmt.Errorf("cache: projection: %s has unexported field %s", v.Type(), v.Type().Field(i).Name)
			}
			if err := e.value(v.Field(i)); err != nil {
				return err
			}
		}
	case reflect.Interface:
		return e.anyValue(v)
	default:
		return fmt.Errorf("cache: projection: unsupported kind %s (%s)", v.Kind(), v.Type())
	}
	return nil
}

// Map tags: 0 nil, 1 inline (first sight), 2 back-reference to an earlier map.
func (e *penc) mapValue(v reflect.Value) error {
	if v.IsNil() {
		e.byte1(0)
		return nil
	}
	ptr := v.Pointer()
	if idx, seen := e.maps[ptr]; seen {
		e.byte1(2)
		e.uvarint(idx)
		return nil
	}
	e.maps[ptr] = uint64(len(e.maps))
	e.byte1(1)
	e.length(v.Len())
	keys := v.MapKeys()
	if v.Type().Key().Kind() == reflect.String {
		sort.Slice(keys, func(i, j int) bool { return keys[i].String() < keys[j].String() })
	}
	for _, k := range keys {
		if err := e.value(k); err != nil {
			return err
		}
		if err := e.value(v.MapIndex(k)); err != nil {
			return err
		}
	}
	return nil
}

// Time tags: 0 zero value, 1 UTC, 2 Local, 3 fixed zone (name, offset).
func (e *penc) timeValue(t time.Time) error {
	if t.IsZero() && t.Location() == time.UTC {
		e.byte1(0)
		return nil
	}
	if t != t.Round(0) {
		// A monotonic reading would be silently dropped. Nothing in the read
		// model parses one (times come from time.Parse), so this is a refusal
		// to persist, not a case to normalise.
		return fmt.Errorf("cache: projection: time carries a monotonic reading")
	}
	switch loc := t.Location(); loc {
	case time.UTC:
		e.byte1(1)
	case time.Local:
		e.byte1(2)
	default:
		name, off := t.Zone()
		e.byte1(3)
		e.str(name)
		e.varint(int64(off))
	}
	e.varint(t.Unix())
	e.varint(int64(t.Nanosecond()))
	return nil
}

// anyValue tags: 0 nil, 1 string, 2 bool, 3 int, 4 int64, 5 uint64, 6 float64,
// 7 []any, 8 map[string]any, 9 []string. Anything else yaml could produce
// (a timestamp scalar, a map with non-string keys) is refused, so a document
// that uses it simply never gets a projection.
func (e *penc) anyValue(v reflect.Value) error {
	if v.IsNil() {
		e.byte1(0)
		return nil
	}
	switch x := v.Interface().(type) {
	case string:
		e.byte1(1)
		e.str(x)
	case bool:
		e.byte1(2)
		e.bool1(x)
	case int:
		e.byte1(3)
		e.varint(int64(x))
	case int64:
		e.byte1(4)
		e.varint(x)
	case uint64:
		e.byte1(5)
		e.uvarint(x)
	case float64:
		e.byte1(6)
		e.uvarint(math.Float64bits(x))
	case []any:
		if x == nil {
			return fmt.Errorf("cache: projection: nil []any inside an interface")
		}
		e.byte1(7)
		e.uvarint(uint64(len(x)))
		for _, el := range x {
			if err := e.anyValue(reflect.ValueOf(&el).Elem()); err != nil {
				return err
			}
		}
	case map[string]any:
		if x == nil {
			return fmt.Errorf("cache: projection: nil map inside an interface")
		}
		e.byte1(8)
		e.uvarint(uint64(len(x)))
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			e.str(k)
			el := x[k]
			if err := e.anyValue(reflect.ValueOf(&el).Elem()); err != nil {
				return err
			}
		}
	case []string:
		if x == nil {
			return fmt.Errorf("cache: projection: nil []string inside an interface")
		}
		e.byte1(9)
		e.uvarint(uint64(len(x)))
		for _, s := range x {
			e.str(s)
		}
	default:
		return fmt.Errorf("cache: projection: unsupported dynamic type %T", x)
	}
	return nil
}

// folded writes one artifact: every exported field through the generic walk,
// then the four unexported ones this package owns, by name. A field added to
// foldedArtifact without a line here is exactly what the layout golden test
// refuses.
func (e *penc) folded(fa *foldedArtifact) error {
	v := reflect.ValueOf(fa).Elem()
	for i := 0; i < v.NumField(); i++ {
		if !v.Type().Field(i).IsExported() {
			continue
		}
		if err := e.value(v.Field(i)); err != nil {
			return fmt.Errorf("%s: %w", v.Type().Field(i).Name, err)
		}
	}
	e.uvarint(uint64(len(fa.registryLateAdopters)))
	e.bool1(fa.registryLateAdopters != nil)
	for _, s := range fa.registryLateAdopters {
		e.str(s)
	}
	e.bool1(fa.observedDeprecatedConsumption)
	e.bool1(fa.moveOwed)
	e.bool1(fa.expired)
	return nil
}

// encodeProjection lays out: magic, codec version, layout digest, key, order
// state, skips, artifacts, then a CRC-32C over everything before it.
func encodeProjection(key projectionKey, order orderState, fa []foldedArtifact, sk []SkippedFile) ([]byte, error) {
	e := &penc{maps: map[uintptr]uint64{}, buf: make([]byte, 0, 1<<20)}
	e.buf = append(e.buf, projectionMagic[:]...)
	e.uvarint(projectionCodecVersion)
	e.str(projectionLayoutDigest())
	e.str(key.Head)
	e.str(key.OwnSystem)
	e.str(key.Manifest)
	e.str(key.Identity)
	e.str(key.Tree)
	e.str(order.head)
	e.varint(order.count)
	paths := make([]string, 0, len(order.seq))
	for p := range order.seq {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	e.uvarint(uint64(len(paths)))
	for _, p := range paths {
		e.str(p)
		e.varint(order.seq[p])
	}
	if err := e.value(reflect.ValueOf(sk)); err != nil {
		return nil, err
	}
	e.bool1(fa != nil)
	e.uvarint(uint64(len(fa)))
	for i := range fa {
		if err := e.folded(&fa[i]); err != nil {
			return nil, err
		}
	}
	e.buf = binary.LittleEndian.AppendUint32(e.buf, projectionChecksum(e.buf))
	return e.buf, nil
}

type pdec struct {
	b    []byte
	maps []reflect.Value
	err  error
}

func (d *pdec) failf(format string, args ...any) {
	if d.err == nil {
		d.err = damaged(format, args...)
	}
}

func (d *pdec) byte1() byte {
	if d.err != nil || len(d.b) < 1 {
		d.failf("short read")
		return 0
	}
	c := d.b[0]
	d.b = d.b[1:]
	return c
}

func (d *pdec) bool1() bool {
	switch d.byte1() {
	case 0:
		return false
	case 1:
		return true
	default:
		d.failf("bad bool")
		return false
	}
}

func (d *pdec) uvarint() uint64 {
	if d.err != nil {
		return 0
	}
	u, n := binary.Uvarint(d.b)
	if n <= 0 {
		d.failf("bad uvarint")
		return 0
	}
	d.b = d.b[n:]
	return u
}

func (d *pdec) varint() int64 {
	if d.err != nil {
		return 0
	}
	i, n := binary.Varint(d.b)
	if n <= 0 {
		d.failf("bad varint")
		return 0
	}
	d.b = d.b[n:]
	return i
}

// count reads an element count and refuses one that cannot fit in what is
// left: every element is at least one byte, so a larger claim is damage, and
// it must not become an allocation.
func (d *pdec) count() int {
	n := d.uvarint()
	if d.err != nil {
		return 0
	}
	if n > uint64(len(d.b)) || n > math.MaxInt {
		d.failf("count %d exceeds remaining %d bytes", n, len(d.b))
		return 0
	}
	return int(n)
}

func (d *pdec) bytesN(n int) []byte {
	if d.err != nil || len(d.b) < n {
		d.failf("short read")
		return nil
	}
	out := d.b[:n:n]
	d.b = d.b[n:]
	return out
}

func (d *pdec) str() string {
	n := d.count()
	return string(d.bytesN(n))
}

func (d *pdec) value(v reflect.Value) {
	if d.err != nil {
		return
	}
	switch v.Kind() {
	case reflect.Bool:
		v.SetBool(d.bool1())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(d.varint())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		v.SetUint(d.uvarint())
	case reflect.String:
		v.SetString(d.str())
	case reflect.Slice:
		d.sliceValue(v)
	case reflect.Map:
		d.mapValue(v)
	case reflect.Struct:
		if v.Type() == timeType {
			v.Set(reflect.ValueOf(d.timeValue()))
			return
		}
		for i := 0; i < v.NumField(); i++ {
			d.value(v.Field(i))
		}
	case reflect.Interface:
		d.anyValue(v)
	default:
		d.failf("unsupported kind %s", v.Kind())
	}
}

func (d *pdec) sliceValue(v reflect.Value) {
	switch d.byte1() {
	case 0:
		return // nil
	case 1:
	default:
		d.failf("bad slice tag")
		return
	}
	n := d.count()
	if d.err != nil {
		return
	}
	if v.Type().Elem().Kind() == reflect.Uint8 {
		out := reflect.MakeSlice(v.Type(), n, n)
		copy(out.Bytes(), d.bytesN(n))
		v.Set(out)
		return
	}
	out := reflect.MakeSlice(v.Type(), n, n)
	for i := 0; i < n && d.err == nil; i++ {
		d.value(out.Index(i))
	}
	v.Set(out)
}

func (d *pdec) mapValue(v reflect.Value) {
	switch d.byte1() {
	case 0:
		return // nil
	case 1:
		n := d.count()
		if d.err != nil {
			return
		}
		m := reflect.MakeMapWithSize(v.Type(), n)
		d.maps = append(d.maps, m) // registered before its entries, as the encoder numbers it
		kt, et := v.Type().Key(), v.Type().Elem()
		for i := 0; i < n && d.err == nil; i++ {
			k := reflect.New(kt).Elem()
			d.value(k)
			el := reflect.New(et).Elem()
			d.value(el)
			if d.err == nil {
				m.SetMapIndex(k, el)
			}
		}
		v.Set(m)
	case 2:
		idx := d.uvarint()
		if d.err != nil {
			return
		}
		if idx >= uint64(len(d.maps)) || !d.maps[idx].Type().AssignableTo(v.Type()) {
			d.failf("bad map back-reference %d", idx)
			return
		}
		v.Set(d.maps[idx])
	default:
		d.failf("bad map tag")
	}
}

func (d *pdec) timeValue() time.Time {
	tag := d.byte1()
	if tag == 0 {
		return time.Time{}
	}
	var name string
	var off int64
	if tag == 3 {
		name = d.str()
		off = d.varint()
	}
	sec, nsec := d.varint(), d.varint()
	if d.err != nil {
		return time.Time{}
	}
	t := time.Unix(sec, nsec)
	switch tag {
	case 1:
		return t.UTC()
	case 2:
		return t // time.Unix is in Local
	case 3:
		return t.In(time.FixedZone(name, int(off)))
	default:
		d.failf("bad time tag")
		return time.Time{}
	}
}

func (d *pdec) anyValue(v reflect.Value) {
	var out any
	switch d.byte1() {
	case 0:
		return
	case 1:
		out = d.str()
	case 2:
		out = d.bool1()
	case 3:
		out = int(d.varint())
	case 4:
		out = d.varint()
	case 5:
		out = d.uvarint()
	case 6:
		out = math.Float64frombits(d.uvarint())
	case 7:
		n := d.count()
		s := make([]any, n)
		for i := 0; i < n && d.err == nil; i++ {
			d.anyValue(reflect.ValueOf(&s[i]).Elem())
		}
		out = s
	case 8:
		n := d.count()
		m := make(map[string]any, n)
		for i := 0; i < n && d.err == nil; i++ {
			k := d.str()
			var el any
			d.anyValue(reflect.ValueOf(&el).Elem())
			m[k] = el
		}
		out = m
	case 9:
		n := d.count()
		s := make([]string, n)
		for i := 0; i < n && d.err == nil; i++ {
			s[i] = d.str()
		}
		out = s
	default:
		d.failf("bad any tag")
	}
	if d.err == nil {
		v.Set(reflect.ValueOf(out))
	}
}

func (d *pdec) folded(fa *foldedArtifact) {
	v := reflect.ValueOf(fa).Elem()
	for i := 0; i < v.NumField(); i++ {
		if v.Type().Field(i).IsExported() {
			d.value(v.Field(i))
		}
	}
	n := d.count()
	if d.bool1() {
		fa.registryLateAdopters = make([]string, n)
		for i := 0; i < n && d.err == nil; i++ {
			fa.registryLateAdopters[i] = d.str()
		}
	}
	fa.observedDeprecatedConsumption = d.bool1()
	fa.moveOwed = d.bool1()
	fa.expired = d.bool1()
}

// storedProjection is what the header alone says about a file.
type storedProjection struct {
	key   projectionKey
	order orderState
}

// decodeProjectionHead verifies the checksum, the magic, the codec version and
// the layout digest, and returns the stored key and commit order together with
// the undecoded remainder (skips and artifacts). Any failure is an error the
// caller treats as "rebuild".
func decodeProjectionHead(raw []byte) (storedProjection, []byte, error) {
	var zero storedProjection
	if len(raw) < len(projectionMagic)+4 {
		return zero, nil, damaged("file too short")
	}
	body, sum := raw[:len(raw)-4], binary.LittleEndian.Uint32(raw[len(raw)-4:])
	if projectionChecksum(body) != sum {
		return zero, nil, damaged("checksum mismatch")
	}
	if [4]byte(body[:4]) != projectionMagic {
		return zero, nil, damaged("bad magic")
	}
	d := &pdec{b: body[4:]}
	if v := d.uvarint(); d.err == nil && v != projectionCodecVersion {
		return zero, nil, damaged("codec version %d, want %d", v, projectionCodecVersion)
	}
	if l := d.str(); d.err == nil && l != projectionLayoutDigest() {
		return zero, nil, damaged("field layout changed")
	}
	var st storedProjection
	st.key.Head = d.str()
	st.key.OwnSystem = d.str()
	st.key.Manifest = d.str()
	st.key.Identity = d.str()
	st.key.Tree = d.str()
	st.order.head = d.str()
	st.order.count = d.varint()
	n := d.count()
	st.order.seq = make(map[string]int64, n)
	for i := 0; i < n && d.err == nil; i++ {
		p := d.str()
		st.order.seq[p] = d.varint()
	}
	if d.err != nil {
		return zero, nil, d.err
	}
	if st.order.head != st.key.Head {
		return zero, nil, damaged("order head differs from key head")
	}
	return st, d.b, nil
}

// decodeProjectionBody decodes the skips and artifacts that follow the head.
func decodeProjectionBody(rest []byte) ([]foldedArtifact, []SkippedFile, error) {
	d := &pdec{b: rest}
	var sk []SkippedFile
	d.value(reflect.ValueOf(&sk).Elem())
	var fa []foldedArtifact
	present := d.bool1()
	n := d.count()
	if present && d.err == nil {
		fa = make([]foldedArtifact, n)
		for i := 0; i < n && d.err == nil; i++ {
			d.folded(&fa[i])
		}
	}
	if d.err != nil {
		return nil, nil, d.err
	}
	if len(d.b) != 0 {
		return nil, nil, damaged("%d trailing bytes", len(d.b))
	}
	return fa, sk, nil
}

var (
	layoutOnce   sync.Once
	layoutDigest string
)

// projectionLayoutDigest is a hash of projectionLayout(). It rides in every
// file, so a layout change that nobody bumped the version for still refuses an
// older file instead of mis-decoding it.
func projectionLayoutDigest() string {
	layoutOnce.Do(func() {
		sum := sha256.Sum256([]byte(projectionLayout()))
		layoutDigest = hex.EncodeToString(sum[:8])
	})
	return layoutDigest
}

// projectionLayout lists every struct reachable from the persisted types, with
// each field's name and type, unexported fields included (marked). It is the
// text projection_golden_test.go pins.
func projectionLayout() string {
	var b strings.Builder
	seen := map[reflect.Type]bool{}
	var walk func(rt reflect.Type)
	walk = func(rt reflect.Type) {
		switch rt.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Array:
			walk(rt.Elem())
			return
		case reflect.Map:
			walk(rt.Key())
			walk(rt.Elem())
			return
		case reflect.Struct:
		default:
			return
		}
		if rt == timeType || seen[rt] {
			return
		}
		seen[rt] = true
		fmt.Fprintf(&b, "%s\n", rt.String())
		for i := 0; i < rt.NumField(); i++ {
			f := rt.Field(i)
			mark := ""
			if !f.IsExported() {
				mark = " (unexported)"
			}
			fmt.Fprintf(&b, "  %s %s%s\n", f.Name, f.Type.String(), mark)
		}
		for i := 0; i < rt.NumField(); i++ {
			walk(rt.Field(i).Type)
		}
	}
	walk(foldedArtifactType)
	walk(skippedFileType)
	return b.String()
}
