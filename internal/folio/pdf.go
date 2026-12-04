package folio

// What folio does not hand over as a ready list is read here from the
// objects of the PDF: the annotations of a page, the fields of a form, the
// signatures and the named destinations. Nothing is changed; writing is the
// work of the other adapter.

import (
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/gen2brain/folio/raster"
	"github.com/gen2brain/folio/syntax"
	"github.com/mevdschee/pdf4win/internal/engine"
)

// userRect turns a rectangle in the space of a PDF page, with y going up,
// into the space of the page as it is shown.
func (d *document) userRect(i int, v []float64) (engine.Rect, bool) {
	if len(v) < 4 {
		return engine.Rect{}, false
	}
	pg, err := d.pdf.Page(i)
	if err != nil {
		return engine.Rect{}, false
	}
	r := raster.Rect{X0: float32(v[0]), Y0: float32(v[1]), X1: float32(v[2]), Y1: float32(v[3])}.Normalized()
	return rect(pg.Matrix(72).ApplyRect(r)).Normalized(), true
}

func (d *document) Annots(i int) []engine.Annot {
	if d.file == nil || i < 0 || i >= d.file.NumPages() {
		return nil
	}
	f := d.file
	var out []engine.Annot
	for index, o := range f.GetArray(f.Page(i).Get("Annots")) {
		a := f.GetDict(o)
		subtype := string(f.GetName(a.Get("Subtype")))
		switch subtype {
		case "", "Link", "Widget", "Popup":
			continue
		}
		if f.GetInt(a.Get("F"), 0)&2 != 0 { // hidden
			continue
		}
		r, ok := d.userRect(i, f.GetFloats(a.Get("Rect")))
		if !ok {
			continue
		}
		annot := engine.Annot{
			Index: index, Type: subtype, Rect: r,
			Contents: textString(f.GetBytes(a.Get("Contents"))),
			Author:   textString(f.GetBytes(a.Get("T"))),
			Modified: parseDate(string(f.GetBytes(a.Get("M")))),
		}
		switch c := f.GetFloats(a.Get("C")); len(c) {
		case 1:
			annot.Color, annot.HasColor = [3]float64{c[0], c[0], c[0]}, true
		case 3:
			annot.Color, annot.HasColor = [3]float64{c[0], c[1], c[2]}, true
		case 4: // cyan, magenta, yellow and black
			k := 1 - c[3]
			annot.Color, annot.HasColor = [3]float64{(1 - c[0]) * k, (1 - c[1]) * k, (1 - c[2]) * k}, true
		}
		if ap := f.GetDict(a.Get("AP")); ap == nil || ap.Get("N") == nil {
			annot.Bare = true
		}
		// Eight numbers for every line of text: the corners of its box.
		quads := f.GetFloats(a.Get("QuadPoints"))
		for ; len(quads) >= 8 && len(annot.Quads) < 1000; quads = quads[8:] {
			x0, y0, x1, y1 := quads[0], quads[1], quads[0], quads[1]
			for k := 2; k < 8; k += 2 {
				x0, x1 = min(x0, quads[k]), max(x1, quads[k])
				y0, y1 = min(y0, quads[k+1]), max(y1, quads[k+1])
			}
			if q, ok := d.userRect(i, []float64{x0, y0, x1, y1}); ok {
				annot.Quads = append(annot.Quads, q)
			}
		}
		out = append(out, annot)
	}
	return out
}

// Field flags, ISO 32000-1 tables 221, 226, 228 and 230.
const (
	ffReadOnly   = 1 << 0
	ffMultiline  = 1 << 12
	ffPassword   = 1 << 13
	ffRadio      = 1 << 15
	ffPushButton = 1 << 16
	ffCombo      = 1 << 17
)

// maxFieldDepth stops a form whose fields go around in circles.
const maxFieldDepth = 32

func (d *document) Fields() []engine.Field {
	if d.file == nil {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.fieldsRead {
		return d.fields
	}
	d.fieldsRead = true
	f := d.file
	form := f.GetDict(f.Catalog().Get("AcroForm"))
	roots := f.GetArray(form.Get("Fields"))
	if len(roots) == 0 {
		return nil
	}
	// A widget does not always say which page it is on, so the pages are
	// asked which widgets they have.
	pageOf := map[syntax.Ref]int{}
	for i := 0; i < f.NumPages(); i++ {
		for _, o := range f.GetArray(f.Page(i).Get("Annots")) {
			if ref, ok := o.(syntax.Ref); ok {
				pageOf[ref] = i
			}
		}
	}
	type inherited struct {
		name  string
		ft    syntax.Name
		flags int64
		value syntax.Object
		opt   syntax.Object
		max   int64
	}
	var walk func(o syntax.Object, in inherited, depth int)
	walk = func(o syntax.Object, in inherited, depth int) {
		dict := f.GetDict(o)
		if dict == nil || depth > maxFieldDepth {
			return
		}
		if t := dict.Get("T"); t != nil {
			part := textString(f.GetBytes(t))
			if in.name != "" {
				in.name += "."
			}
			in.name += part
		}
		if ft := f.GetName(dict.Get("FT")); ft != "" {
			in.ft = ft
		}
		if dict.Get("Ff") != nil {
			in.flags = f.GetInt(dict.Get("Ff"), 0)
		}
		if v := dict.Get("V"); v != nil {
			in.value = v
		}
		if opt := dict.Get("Opt"); opt != nil {
			in.opt = opt
		}
		if dict.Get("MaxLen") != nil {
			in.max = f.GetInt(dict.Get("MaxLen"), 0)
		}
		kids := f.GetArray(dict.Get("Kids"))
		if f.GetName(dict.Get("Subtype")) != "Widget" || in.ft == "" {
			for _, k := range kids {
				walk(k, in, depth+1)
			}
			return
		}
		ref, _ := o.(syntax.Ref)
		page, ok := pageOf[ref]
		if !ok {
			if p, isRef := dict.Get("P").(syntax.Ref); isRef {
				page, ok = f.PageIndex(p), true
			}
		}
		if !ok || page < 0 || f.GetInt(dict.Get("F"), 0)&2 != 0 {
			return
		}
		r, ok := d.userRect(page, f.GetFloats(dict.Get("Rect")))
		if !ok || r.Empty() {
			return
		}
		field := engine.Field{
			Name: in.name, Page: page, Rect: r,
			ReadOnly: in.flags&ffReadOnly != 0,
			MaxLen:   int(in.max),
		}
		if ap := f.GetDict(dict.Get("AP")); ap == nil || ap.Get("N") == nil {
			field.Bare = true
		}
		switch in.ft {
		case "Tx":
			field.Type = engine.FieldText
			field.Multi = in.flags&ffMultiline != 0
			field.Password = in.flags&ffPassword != 0
			field.Value = d.fieldValue(in.value)
		case "Btn":
			switch {
			case in.flags&ffPushButton != 0:
				field.Type = engine.FieldButton
			case in.flags&ffRadio != 0:
				field.Type = engine.FieldRadio
			default:
				field.Type = engine.FieldCheck
			}
			field.Value = d.fieldValue(in.value)
			field.OnValue = d.onValue(dict)
		case "Ch":
			field.Type = engine.FieldList
			if in.flags&ffCombo != 0 {
				field.Type = engine.FieldCombo
			}
			field.Value = d.fieldValue(in.value)
			for _, o := range f.GetArray(in.opt) {
				if pair := f.GetArray(o); len(pair) == 2 { // the value and what is shown
					field.Options = append(field.Options, textString(f.GetBytes(pair[1])))
				} else {
					field.Options = append(field.Options, textString(f.GetBytes(o)))
				}
			}
		case "Sig":
			field.Type = engine.FieldSignature
		default:
			return
		}
		d.fields = append(d.fields, field)
	}
	for _, o := range roots {
		walk(o, inherited{}, 0)
	}
	return d.fields
}

// fieldValue reads /V: a string, a name (of a check box), or the first of a
// list of strings.
func (d *document) fieldValue(o syntax.Object) string {
	f := d.file
	switch v := f.Resolve(o).(type) {
	case syntax.Name:
		return string(v)
	case syntax.String:
		return textString(v)
	case syntax.Array:
		if len(v) > 0 {
			return textString(f.GetBytes(v[0]))
		}
	}
	return ""
}

// onValue is the state of a check box or radio button that is not "Off".
func (d *document) onValue(widget syntax.Dict) string {
	f := d.file
	normal := f.GetDict(f.GetDict(widget.Get("AP")).Get("N"))
	for _, k := range normal.Keys() {
		if k != "Off" {
			return string(k)
		}
	}
	return "Yes"
}

func (d *document) Signatures() []engine.Signature {
	if d.file == nil {
		return nil
	}
	f := d.file
	var out []engine.Signature
	form := f.GetDict(f.Catalog().Get("AcroForm"))
	var walk func(o syntax.Object, name string, depth int)
	walk = func(o syntax.Object, name string, depth int) {
		dict := f.GetDict(o)
		if dict == nil || depth > maxFieldDepth {
			return
		}
		if t := dict.Get("T"); t != nil {
			if name != "" {
				name += "."
			}
			name += textString(f.GetBytes(t))
		}
		if f.GetName(dict.Get("FT")) == "Sig" {
			if v := f.GetDict(dict.Get("V")); v != nil {
				sig := engine.Signature{
					Field:    name,
					Signer:   textString(f.GetBytes(v.Get("Name"))),
					Reason:   textString(f.GetBytes(v.Get("Reason"))),
					Location: textString(f.GetBytes(v.Get("Location"))),
					Time:     parseDate(string(f.GetBytes(v.Get("M")))),
					Page:     -1,
				}
				if p, ok := dict.Get("P").(syntax.Ref); ok {
					sig.Page = f.PageIndex(p)
				}
				out = append(out, sig)
			}
		}
		for _, k := range f.GetArray(dict.Get("Kids")) {
			walk(k, name, depth+1)
		}
	}
	for _, o := range f.GetArray(form.Get("Fields")) {
		walk(o, "", 0)
	}
	return out
}

func (d *document) NamedDest(name string) (int, engine.Point, bool) {
	if d.file == nil || name == "" {
		return 0, engine.Point{}, false
	}
	f := d.file
	cat := f.Catalog()
	dest := f.NameTreeLookup(f.GetDict(cat.Get("Names")).Get("Dests"), name)
	if dest == nil {
		dest = f.GetDict(cat.Get("Dests")).Get(syntax.Name(name)) // PDF 1.1
	}
	if dict := f.GetDict(dest); dict != nil {
		dest = dict.Get("D")
	}
	arr := f.GetArray(dest)
	if len(arr) == 0 {
		return 0, engine.Point{}, false
	}
	page := -1
	switch p := arr[0].(type) {
	case syntax.Ref:
		page = f.PageIndex(p)
	case syntax.Integer:
		page = int(p)
	}
	if page < 0 || page >= f.NumPages() {
		return 0, engine.Point{}, false
	}
	var at raster.Point
	if len(arr) >= 4 && f.GetName(arr[1]) == "XYZ" {
		at = raster.Point{X: float32(f.GetFloat(arr[2], 0)), Y: float32(f.GetFloat(arr[3], 0))}
	} else if len(arr) >= 3 && (f.GetName(arr[1]) == "FitH" || f.GetName(arr[1]) == "FitBH") {
		at = raster.Point{X: 1, Y: float32(f.GetFloat(arr[2], 0))}
	}
	return page, d.destPoint(page, at), true
}

// textString decodes a PDF text string: UTF-16 or UTF-8 after a byte order
// mark, and PDFDocEncoding without one.
func textString(b []byte) string {
	switch {
	case len(b) >= 2 && b[0] == 0xFE && b[1] == 0xFF:
		u := make([]uint16, 0, len(b)/2)
		for i := 2; i+1 < len(b); i += 2 {
			u = append(u, uint16(b[i])<<8|uint16(b[i+1]))
		}
		return string(utf16.Decode(u))
	case len(b) >= 2 && b[0] == 0xFF && b[1] == 0xFE:
		u := make([]uint16, 0, len(b)/2)
		for i := 2; i+1 < len(b); i += 2 {
			u = append(u, uint16(b[i+1])<<8|uint16(b[i]))
		}
		return string(utf16.Decode(u))
	case len(b) >= 3 && b[0] == 0xEF && b[1] == 0xBB && b[2] == 0xBF:
		return strings.ToValidUTF8(string(b[3:]), "�")
	}
	var sb strings.Builder
	for _, c := range b {
		switch {
		case c >= 0x18 && c <= 0x1F:
			sb.WriteRune(pdfDocLow[c-0x18])
		case c >= 0x80 && c <= 0xA0:
			if r := pdfDocHigh[c-0x80]; r != 0 {
				sb.WriteRune(r)
			}
		default:
			sb.WriteRune(rune(c))
		}
	}
	return sb.String()
}

// The characters of PDFDocEncoding that are not Latin-1, ISO 32000-1 D.3.
var (
	pdfDocLow  = [8]rune{0x02D8, 0x02C7, 0x02C6, 0x02D9, 0x02DD, 0x02DB, 0x02DA, 0x02DC}
	pdfDocHigh = [33]rune{
		0x2022, 0x2020, 0x2021, 0x2026, 0x2014, 0x2013, 0x0192, 0x2044,
		0x2039, 0x203A, 0x2212, 0x2030, 0x201E, 0x201C, 0x201D, 0x2018,
		0x2019, 0x201A, 0x2122, 0xFB01, 0xFB02, 0x0141, 0x0152, 0x0160,
		0x0178, 0x017D, 0x0131, 0x0142, 0x0153, 0x0161, 0x017E, 0, 0x20AC,
	}
)

// parseDate reads a PDF date, D:YYYYMMDDHHmmSS+HH'mm', of which everything
// after the year may be missing. The zero time is no date.
func parseDate(s string) time.Time {
	s = strings.TrimPrefix(strings.TrimSpace(s), "D:")
	if !utf8.ValidString(s) {
		return time.Time{}
	}
	num := func(from, to, def int) (int, bool) {
		if len(s) < to {
			return def, true
		}
		n := 0
		for _, c := range s[from:to] {
			if c < '0' || c > '9' {
				return 0, false
			}
			n = n*10 + int(c-'0')
		}
		return n, true
	}
	year, ok := num(0, 4, 0)
	if !ok || len(s) < 4 {
		return time.Time{}
	}
	month, ok1 := num(4, 6, 1)
	day, ok2 := num(6, 8, 1)
	hour, ok3 := num(8, 10, 0)
	minute, ok4 := num(10, 12, 0)
	second, ok5 := num(12, 14, 0)
	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 {
		return time.Time{}
	}
	loc := time.UTC
	if len(s) > 14 && (s[14] == '+' || s[14] == '-') {
		zone := strings.ReplaceAll(s[15:], "'", "")
		zh, zm := 0, 0
		if len(zone) >= 2 {
			zh = int(zone[0]-'0')*10 + int(zone[1]-'0')
		}
		if len(zone) >= 4 {
			zm = int(zone[2]-'0')*10 + int(zone[3]-'0')
		}
		offset := zh*3600 + zm*60
		if s[14] == '-' {
			offset = -offset
		}
		if zh >= 0 && zh < 24 && zm >= 0 && zm < 60 {
			loc = time.FixedZone("", offset)
		}
	}
	return time.Date(year, time.Month(month), day, hour, minute, second, 0, loc)
}
