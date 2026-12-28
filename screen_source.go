package main

import (
	"errors"
	"fmt"
	"html"
	"io"
	"regexp"
	"slices"
	"strings"

	nethtml "golang.org/x/net/html"
)

// This file finds elements in a screen's source and changes them in place.  Everything works on byte
// positions in the original text instead of re-writing the whole document, so that templates, comments
// and formatting that aren't part of a change are left exactly how they were.

// element is one html element in a source file.
type element struct {
	tag      string
	start    int // position of the < in the start tag
	startEnd int // just past the > of the start tag
	innerEnd int // position of the end tag, or startEnd if there isn't one
	end      int // just past the end tag
	closed   bool
	parent   *element
	children []*element
}

// attribute is one attribute in a start tag.  Positions are in the whole source.
type attribute struct {
	name       string
	raw        string // value as written, without quotes
	start, end int
}

var void_tags = []string{"area", "base", "br", "col", "embed", "hr", "img", "input", "link", "meta", "source", "track", "wbr"}

// parse_elements returns every element in the source, in order.
func parse_elements(src string) ([]*element, error) {
	z := nethtml.NewTokenizer(strings.NewReader(src))
	var all, open []*element
	pos := 0
	for {
		kind := z.Next()
		start := pos
		pos += len(z.Raw())
		switch kind {
		case nethtml.ErrorToken:
			if err := z.Err(); err != nil && !errors.Is(err, io.EOF) {
				return nil, err
			}
			return all, nil

		case nethtml.StartTagToken, nethtml.SelfClosingTagToken:
			name, _ := z.TagName()
			el := &element{tag: string(name), start: start, startEnd: pos, innerEnd: pos, end: pos}
			if len(open) > 0 {
				el.parent = open[len(open)-1]
				el.parent.children = append(el.parent.children, el)
			}
			all = append(all, el)
			if slices.Contains(void_tags, el.tag) {
				el.closed = true
			} else {
				open = append(open, el)
			}

		case nethtml.EndTagToken:
			name, _ := z.TagName()
			// Close the nearest one that matches.  Anything inside of it that was never closed
			// stays marked that way.
			for i := len(open) - 1; i >= 0; i-- {
				if open[i].tag == string(name) {
					open[i].innerEnd, open[i].end, open[i].closed = start, pos, true
					open = open[:i]
					break
				}
			}
		}
	}
}

func element_at(src string, start int) (*element, error) {
	all, err := parse_elements(src)
	if err != nil {
		return nil, err
	}
	for _, el := range all {
		if el.start == start {
			return el, nil
		}
	}
	return nil, fmt.Errorf("no element at position %d", start)
}

// name_end is the position just past the tag name in an element's start tag.
func (el *element) name_end() int {
	return el.start + 1 + len(el.tag)
}

var attr_re = regexp.MustCompile(`([^\s"'>/=]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'>]+)))?`)

func (el *element) attributes(src string) []attribute {
	var attrs []attribute
	base := el.name_end()
	for _, m := range attr_re.FindAllStringSubmatchIndex(src[base:el.startEnd-1], -1) {
		a := attribute{
			name:  strings.ToLower(src[base+m[2] : base+m[3]]),
			start: base + m[0],
			end:   base + m[1],
		}
		for i := 4; i < len(m); i += 2 {
			if m[i] >= 0 {
				a.raw = src[base+m[i] : base+m[i+1]]
			}
		}
		attrs = append(attrs, a)
	}
	return attrs
}

func has_template(s string) bool {
	return strings.Contains(s, "{{") || strings.Contains(s, "{%") || strings.Contains(s, "{#")
}

// escape_text makes text safe for html.  Screens don't all declare an encoding, so anything that isn't
// plain ascii is written as a character reference.
func escape_text(s string) string {
	var b strings.Builder
	for _, r := range strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\u00a0", "&nbsp;").Replace(s) {
		if r > 126 {
			fmt.Fprintf(&b, "&#%d;", r)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func escape_attr(s string) string {
	return strings.ReplaceAll(escape_text(s), `"`, "&quot;")
}

var attr_name_re = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// set_attributes changes, adds or (with a nil value) removes attributes.
func set_attributes(src string, el *element, set map[string]*string) (string, error) {
	tag := src[el.start:el.startEnd]
	if strings.Contains(tag, "{%") {
		return "", fmt.Errorf("this element's tag has template code in it, edit it by hand")
	}
	names := make([]string, 0, len(set))
	for name := range set {
		names = append(names, name)
	}
	slices.Sort(names)

	type change struct {
		start, end int
		text       string
	}
	var changes []change
	added := ""
	attrs := el.attributes(src)
	for _, name := range names {
		if !attr_name_re.MatchString(name) {
			return "", fmt.Errorf("bad attribute name %q", name)
		}
		value := set[name]
		i := slices.IndexFunc(attrs, func(a attribute) bool { return a.name == name })
		switch {
		case i < 0 && value == nil:
		case i < 0:
			added += fmt.Sprintf(` %s="%s"`, name, escape_attr(*value))
		case has_template(attrs[i].raw):
			return "", fmt.Errorf("%s has template code in it, edit it by hand", name)
		case value == nil:
			start := attrs[i].start
			for strings.ContainsRune(" \t\r\n", rune(src[start-1])) {
				start--
			}
			changes = append(changes, change{start, attrs[i].end, ""})
		default:
			changes = append(changes, change{attrs[i].start, attrs[i].end, fmt.Sprintf(`%s="%s"`, name, escape_attr(*value))})
		}
	}
	if added != "" {
		at := el.name_end()
		if len(attrs) > 0 {
			at = attrs[len(attrs)-1].end
		}
		changes = append(changes, change{at, at, added})
	}
	// Work from the back so that the earlier positions stay right.
	slices.SortStableFunc(changes, func(a, b change) int { return b.start - a.start })
	for i, c := range changes {
		// An addition can be at the very end of an attribute that is being changed: do it first.
		if i > 0 && c.end > changes[i-1].start {
			return "", fmt.Errorf("changes overlap")
		}
		src = src[:c.start] + c.text + src[c.end:]
	}
	return src, nil
}

type option struct {
	Value string `json:"value"`
	Text  string `json:"text"`
	Class string `json:"class"`
}

// options reads a select's options.  It fails if there is anything in there that writing them back
// would lose.
func (el *element) options(src string) ([]option, error) {
	if has_template(src[el.startEnd:el.innerEnd]) {
		return nil, fmt.Errorf("the options have template code in them")
	}
	opts := []option{}
	for _, child := range el.children {
		if child.tag != "option" || !child.closed || len(child.children) > 0 {
			return nil, fmt.Errorf("the options are not a simple list")
		}
		opt := option{Text: strings.TrimSpace(html.UnescapeString(src[child.startEnd:child.innerEnd]))}
		for _, a := range child.attributes(src) {
			switch a.name {
			case "value":
				opt.Value = html.UnescapeString(a.raw)
			case "class":
				opt.Class = html.UnescapeString(a.raw)
			default:
				return nil, fmt.Errorf("an option has a %s attribute", a.name)
			}
		}
		opts = append(opts, opt)
	}
	return opts, nil
}

func set_options(src string, el *element, opts []option) (string, error) {
	if el.tag != "select" || !el.closed {
		return "", fmt.Errorf("not a select")
	}
	if _, err := el.options(src); err != nil {
		return "", err
	}
	indent := indent_at(src, el.start)
	var b strings.Builder
	for _, o := range opts {
		fmt.Fprintf(&b, "\n%s\t<option value=\"%s\"", indent, escape_attr(o.Value))
		if o.Class != "" {
			fmt.Fprintf(&b, ` class="%s"`, escape_attr(o.Class))
		}
		fmt.Fprintf(&b, ">%s</option>", escape_text(o.Text))
	}
	b.WriteString("\n" + indent)
	return src[:el.startEnd] + b.String() + src[el.innerEnd:], nil
}

// text returns an element's text if that is all it has in it.
func (el *element) text(src string) (string, bool) {
	inner := src[el.startEnd:el.innerEnd]
	if !el.closed || len(el.children) > 0 || el.innerEnd == el.end || has_template(inner) || strings.Contains(inner, "<!--") {
		return "", false
	}
	return strings.TrimSpace(html.UnescapeString(inner)), true
}

func set_text(src string, el *element, text string) (string, error) {
	if _, ok := el.text(src); !ok {
		return "", fmt.Errorf("this element has more than text in it")
	}
	inner := src[el.startEnd:el.innerEnd]
	trimmed := strings.TrimSpace(inner)
	before, after := "", ""
	if trimmed != "" {
		before, after, _ = strings.Cut(inner, trimmed)
	}
	return src[:el.startEnd] + before + escape_text(strings.TrimSpace(text)) + after + src[el.innerEnd:], nil
}

// indent_at returns the whitespace at the start of the line that pos is on.
func indent_at(src string, pos int) string {
	line := src[strings.LastIndexByte(src[:pos], '\n')+1 : pos]
	return line[:len(line)-len(strings.TrimLeft(line, " \t"))]
}

// line_span is what has to go when an element is removed: the element, plus the rest of its lines if
// there is nothing else on them.
func (el *element) line_span(src string) (int, int) {
	start, end := el.start, el.end
	for start > 0 && (src[start-1] == ' ' || src[start-1] == '\t') {
		start--
	}
	for end < len(src) && (src[end] == ' ' || src[end] == '\t' || src[end] == '\r') {
		end++
	}
	if (start == 0 || src[start-1] == '\n') && (end == len(src) || src[end] == '\n') {
		return start, min(end+1, len(src))
	}
	return el.start, el.end
}

func delete_element(src string, el *element) (string, error) {
	if !el.closed {
		return "", fmt.Errorf("this <%s> is never closed, so there's no telling where it ends", el.tag)
	}
	start, end := el.line_span(src)
	return src[:start] + src[end:], nil
}

// insert_html puts html before, after or inside (at the end of) an element, on lines of its own.  It
// returns the new source and the position of the inserted html in it.
func insert_html(src string, target *element, where string, fragment string) (string, int, error) {
	if !target.closed {
		return "", 0, fmt.Errorf("the <%s> there is never closed, so there's no telling where it ends", target.tag)
	}
	indent := indent_at(src, target.start)
	var at int
	switch where {
	case "before":
		at = target.start
	case "after":
		at = target.end
	case "inside":
		if target.innerEnd == target.end {
			return "", 0, fmt.Errorf("nothing can go inside of a <%s>", target.tag)
		}
		at = target.innerEnd
		// Go in front of the whitespace that lines up the end tag.
		for at > target.startEnd && strings.IndexByte(" \t\r\n", src[at-1]) >= 0 {
			at--
		}
		indent += "\t"
	default:
		return "", 0, fmt.Errorf("bad position %q", where)
	}

	fragment = reindent(strings.TrimSpace(fragment), indent)
	switch where {
	case "before":
		return src[:at] + fragment + "\n" + indent + src[at:], at, nil
	case "after":
		return src[:at] + "\n" + indent + fragment + src[at:], at + 1 + len(indent), nil
	}
	tail := ""
	if at == target.innerEnd {
		tail = "\n" + indent_at(src, target.start) // the end tag was right up against the content
	}
	return src[:at] + "\n" + indent + fragment + tail + src[at:], at + 1 + len(indent), nil
}

// reindent shifts every line after the first so that the last line has the given indent.
func reindent(fragment string, indent string) string {
	lines := strings.Split(fragment, "\n")
	last := lines[len(lines)-1]
	old := last[:len(last)-len(strings.TrimLeft(last, " \t"))]
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "" {
			continue
		}
		if rest, ok := strings.CutPrefix(lines[i], old); ok {
			lines[i] = indent + rest
		}
	}
	return strings.Join(lines, "\n")
}

// move_element takes an element out and puts it back somewhere else in the same file.
func move_element(src string, el *element, target *element, where string) (string, int, error) {
	for p := target; p != nil; p = p.parent {
		if p.start == el.start {
			return "", 0, fmt.Errorf("an element can't be moved inside of itself")
		}
	}
	if !el.closed {
		return "", 0, fmt.Errorf("this <%s> is never closed, so there's no telling where it ends", el.tag)
	}
	// The indent in front of the first line isn't part of the element, so lines after it only line up
	// with it if they are compared to the last one, which is what reindent does.
	fragment := src[el.start:el.end]
	start, end := el.line_span(src)
	if target.start > el.start {
		// Insert first since that doesn't change where the element is.
		out, at, err := insert_html(src, target, where, fragment)
		if err != nil {
			return "", 0, err
		}
		return out[:start] + out[end:], at - (end - start), nil
	}
	// The target is in front of or around the element.  Take it out first, then find the target again:
	// its start is still in the same place.
	out := src[:start] + src[end:]
	moved, err := element_at(out, target.start)
	if err != nil {
		return "", 0, err
	}
	return insert_html(out, moved, where, fragment)
}

// skip_annotate are elements that can't be picked in the editor.
var skip_annotate = []string{"script", "style", "option", "link", "meta", "title", "head", "html", "body"}

// annotate adds an attribute to every element's start tag that says where it came from.
func annotate(src string, file string) string {
	all, err := parse_elements(src)
	if err != nil {
		return src
	}
	var b strings.Builder
	last := 0
	for _, el := range all {
		if slices.Contains(skip_annotate, el.tag) {
			continue
		}
		b.WriteString(src[last:el.name_end()])
		fmt.Fprintf(&b, ` hmi-src="%s:%d"`, html.EscapeString(file), el.start)
		last = el.name_end()
	}
	b.WriteString(src[last:])
	return b.String()
}
