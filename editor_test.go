package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func ptr(s string) *string { return &s }

func find(t *testing.T, src string, containing string) *element {
	t.Helper()
	at := strings.Index(src, containing)
	if at < 0 {
		t.Fatalf("%q isn't in the source", containing)
	}
	el, err := element_at(src, at)
	if err != nil {
		t.Fatal(err)
	}
	return el
}

func test_screens(t *testing.T) map[string]string {
	dir := os.Getenv("HMI_TEST_SCREENS") // to try this on some other set of screens
	if dir == "" {
		dir = "screens"
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.html"))
	if len(files) == 0 {
		t.Fatal("no screens found")
	}
	screens := map[string]string{}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		screens[f] = string(data)
	}
	return screens
}

func TestSetAttributes(t *testing.T) {
	for _, c := range []struct {
		src  string
		set  map[string]*string
		want string
	}{
		{`<p a="1" b='2' c>x</p>`, map[string]*string{"b": ptr("3")}, `<p a="1" b="3" c>x</p>`},
		{`<p a="1" b='2' c>x</p>`, map[string]*string{"a": nil, "d": ptr(`"<&`)}, `<p b='2' c d="&quot;&lt;&amp;">x</p>`},
		{`<p a="1">x</p>`, map[string]*string{"a": ptr("2"), "b": ptr("3")}, `<p a="2" b="3">x</p>`},
		{`<p a="1">x</p>`, map[string]*string{"a": nil, "b": ptr("3")}, `<p b="3">x</p>`},
		{"<p\n\ta=1\n\tb=\"2\"\n>x</p>", map[string]*string{"a": ptr("5")}, "<p\n\ta=\"5\"\n\tb=\"2\"\n>x</p>"},
		{`<br>`, map[string]*string{"class": ptr("°")}, `<br class="&#176;">`},
		{`<p a="1">x</p>`, map[string]*string{"z": nil}, `<p a="1">x</p>`},
	} {
		el, err := element_at(c.src, 0)
		if err != nil {
			t.Fatal(err)
		}
		got, err := set_attributes(c.src, el, c.set)
		if err != nil || got != c.want {
			t.Errorf("%s: got %q, %v\nwant %q", c.src, got, err, c.want)
		}
	}
	src := `<p a="{{x}}">x</p>`
	el, _ := element_at(src, 0)
	if _, err := set_attributes(src, el, map[string]*string{"a": ptr("1")}); err == nil {
		t.Error("template code should not be replaced")
	}
}

func TestTextAndOptions(t *testing.T) {
	src := "<div>\n\t<b>\n\t\tOld &amp; x\n\t</b>\n\t<select a=\"1\">\n\t\t<option value=\"0\">Off</option>\n\t</select>\n</div>"
	got, err := set_text(src, find(t, src, "<b>"), "New <°>")
	if err != nil || !strings.Contains(got, "<b>\n\t\tNew &lt;&#176;&gt;\n\t</b>") {
		t.Errorf("%q %v", got, err)
	}
	if _, err := set_text(src, find(t, src, "<div>"), "x"); err == nil {
		t.Error("replaced an element with children by text")
	}
	got, err = set_options(src, find(t, src, "<select"), []option{{"0", "Off", ""}, {"1", "On", "ok"}})
	want := "<select a=\"1\">\n\t\t<option value=\"0\">Off</option>\n\t\t<option value=\"1\" class=\"ok\">On</option>\n\t</select>"
	if err != nil || !strings.Contains(got, want) {
		t.Errorf("%q %v", got, err)
	}
}

func TestMoveInsertDelete(t *testing.T) {
	src := "<div>\n\t<div id=\"one\">\n\t\t<p>a</p>\n\t\t<p>b</p>\n\t</div>\n\t<div id=\"two\">\n\t</div>\n</div>\n"
	a, one, two := find(t, src, "<p>a"), find(t, src, `<div id="one"`), find(t, src, `<div id="two"`)

	check := func(name, got string, at int, err error, want, start string) {
		t.Helper()
		if err != nil || got != want {
			t.Errorf("%s: %v\ngot  %q\nwant %q", name, err, got, want)
		} else if !strings.HasPrefix(got[at:], start) {
			t.Errorf("%s: position points at %q", name, got[at:])
		}
	}
	got, at, err := move_element(src, a, two, "inside")
	check("move into", got, at, err, "<div>\n\t<div id=\"one\">\n\t\t<p>b</p>\n\t</div>\n\t<div id=\"two\">\n\t\t<p>a</p>\n\t</div>\n</div>\n", "<p>a")
	got, at, err = move_element(src, two, one, "before")
	check("move up", got, at, err, "<div>\n\t<div id=\"two\">\n\t</div>\n\t<div id=\"one\">\n\t\t<p>a</p>\n\t\t<p>b</p>\n\t</div>\n</div>\n", `<div id="two"`)
	got, at, err = move_element(src, a, one, "after")
	check("move out", got, at, err, "<div>\n\t<div id=\"one\">\n\t\t<p>b</p>\n\t</div>\n\t<p>a</p>\n\t<div id=\"two\">\n\t</div>\n</div>\n", "<p>a")
	got, at, err = insert_html(src, two, "inside", "<ul>\n\t<li>x</li>\n</ul>")
	check("insert", got, at, err, strings.Replace(src, "<div id=\"two\">\n", "<div id=\"two\">\n\t\t<ul>\n\t\t\t<li>x</li>\n\t\t</ul>\n", 1), "<ul>")
	if _, _, err = move_element(src, one, find(t, src, "<p>b"), "after"); err == nil {
		t.Error("moved an element into itself")
	}
}

// Tries things on every element of real screens.
func TestRealScreens(t *testing.T) {
	mark := regexp.MustCompile(` hmi-src="[^"]*"`)
	moves := 0
	for file, src := range test_screens(t) {
		if got := mark.ReplaceAllString(annotate(src, "f.html"), ""); got != src {
			t.Errorf("%s: annotating changed more than it should", file)
		}
		all, err := parse_elements(src)
		if err != nil {
			t.Fatal(err)
		}
		for _, el := range all {
			// Setting and removing an attribute has to be exactly reversible.
			changed, err := set_attributes(src, el, map[string]*string{"hmi-test": ptr("x")})
			if err != nil {
				t.Errorf("%s:%d: %v", file, el.start, err)
				continue
			}
			again, err := element_at(changed, el.start)
			if err != nil {
				t.Fatal(err)
			}
			if back, err := set_attributes(changed, again, map[string]*string{"hmi-test": nil}); err != nil || back != src {
				t.Errorf("%s:%d: attribute didn't come back out: %v", file, el.start, err)
			}

			// So does swapping neighbors.
			if el.parent == nil || !el.closed {
				continue
			}
			for i, next := range el.parent.children[1:] {
				if el.parent.children[i] != el || !next.closed {
					continue
				}
				moved, at, err := move_element(src, el, next, "after")
				if err != nil {
					t.Errorf("%s:%d: %v", file, el.start, err)
					continue
				}
				if moved[at:at+el.end-el.start] != src[el.start:el.end] && indent_at(src, el.start) == indent_at(src, next.start) {
					t.Errorf("%s:%d: element changed when moved", file, el.start)
				}
				if strings.Join(strings.Fields(moved), "") == strings.Join(strings.Fields(src), "") && src[el.start:el.end] != src[next.start:next.end] {
					t.Errorf("%s:%d: move did nothing", file, el.start)
				}
				if len(strings.Join(strings.Fields(moved), "")) != len(strings.Join(strings.Fields(src), "")) {
					t.Errorf("%s:%d: move lost or added something", file, el.start)
				}
				moves++
			}
		}
	}
	if moves < 20 {
		t.Errorf("only %d moves were tried", moves)
	}
}

func TestEditorServer(t *testing.T) {
	dir := t.TempDir()
	defer func(old string, on bool) {
		*screenDir, *editEnabled, undo_stack, drafts = old, on, nil, map[string]draft{}
	}(*screenDir, *editEnabled)
	*screenDir, *editEnabled = dir, true
	original := "{% include 'nav.html' %}\n<div class=\"card\">\n\t<div hmi-read=\"A\"></div>\n</div>\n"
	files := map[string]string{
		"s.html":    original,
		"nav.html":  "<nav><a href=\"/\">Home</a></nav>\n",
		"main.html": "<body>{{ Body | safe }}{% if editable %}EDITLINK{% endif %}</body>",
	}
	for name, src := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0640); err != nil {
			t.Fatal(err)
		}
	}
	mux := http.NewServeMux()
	register_editor(mux)
	do := func(method, path, content_type string, body any) (int, string) {
		data, _ := json.Marshal(body)
		req := httptest.NewRequest(method, path, bytes.NewReader(data))
		req.Header.Set("Content-Type", content_type)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}
	on_disk := func() string {
		data, _ := os.ReadFile(filepath.Join(dir, "s.html"))
		return string(data)
	}

	code, page := do("GET", "/edit/s", "", nil)
	if code != 200 || !strings.Contains(page, `hmi-src="nav.html:0"`) || !strings.Contains(page, `hmi-src="s.html:25"`) || !strings.Contains(page, "EDITLINK") {
		t.Fatalf("%d %s", code, page)
	}

	edit := edit_request{Screen: "s", File: "s.html", Hash: source_hash(original), Action: "update",
		Start: strings.Index(original, "<div hmi-read"), Attrs: map[string]*string{"hmi-read": ptr("B")}}
	if code, _ := do("POST", "/editor/change", "text/plain", edit); code != 415 {
		t.Errorf("a plain form post got %d", code)
	}
	bad := edit
	bad.Attrs = map[string]*string{"hmi-read": ptr("{% if %}")}
	if code, _ := do("POST", "/editor/change", "application/json", bad); code != 422 || on_disk() != original {
		t.Errorf("breaking the template got %d", code)
	}
	bad = edit
	bad.File = "../s.html"
	if code, _ := do("POST", "/editor/change", "application/json", bad); code == 200 {
		t.Error("got out of the screen directory")
	}
	if code, body := do("POST", "/editor/change", "application/json", edit); code != 200 || on_disk() != original {
		t.Errorf("update should only change the draft: %d %s", code, body)
	}
	if _, page := do("GET", "/edit/s", "", nil); !strings.Contains(page, `hmi-read="B"`) || !strings.Contains(page, `"unsaved":["s.html"]`) {
		t.Errorf("the draft isn't shown: %s", page)
	}
	if code, _ := do("POST", "/editor/change", "application/json", edit); code != 409 {
		t.Errorf("an out of date change got %d", code)
	}
	if code, body := do("POST", "/editor/undo", "application/json", struct{}{}); code != 200 || on_disk() != original {
		t.Errorf("undo: %d %s", code, body)
	}
	if len(drafts) != 0 {
		t.Error("undoing everything should leave nothing to save")
	}

	empty := struct{}{}
	changed := strings.Replace(original, `"A"`, `"B"`, 1)
	do("POST", "/editor/change", "application/json", edit)
	if code, _ := do("POST", "/editor/discard", "application/json", empty); code != 200 || len(drafts) != 0 {
		t.Errorf("discard: %d", code)
	}
	do("POST", "/editor/change", "application/json", edit)
	if code, body := do("POST", "/editor/save", "application/json", empty); code != 200 || on_disk() != changed || len(drafts) != 0 {
		t.Errorf("save: %d %s", code, body)
	}
	// Undo still works after a save, as a new unsaved change.
	if code, _ := do("POST", "/editor/undo", "application/json", empty); code != 200 || on_disk() != changed || drafts["s.html"].src != original {
		t.Errorf("undo after save: %d", code)
	}
	// Someone else's change must not get overwritten.
	os.WriteFile(filepath.Join(dir, "s.html"), []byte("theirs"), 0640)
	if code, _ := do("POST", "/editor/save", "application/json", empty); code != 409 || on_disk() != "theirs" {
		t.Errorf("saving over another change: %d", code)
	}
	if info, _ := os.Stat(filepath.Join(dir, "s.html")); info.Mode().Perm() != 0640 {
		t.Errorf("file mode changed to %v", info.Mode())
	}
}

func TestPrefixes(t *testing.T) {
	defer func(old string) { *screenDir = old }(*screenDir)
	*screenDir = t.TempDir()
	src := `<div hmi-read=".orphan"></div>
<div hmi-prefix=".Part"><div hmi-read=".orphan"></div></div>
<div hmi-prefix="PLC/Program:Main" hmi-read=".Same">
	<div hmi-read=".Speed"></div>
	<div hmi-write="Other/Tag"></div>
	<div hmi-read="Bare"></div>
	<div hmi-prefix=".Motor[1]">
		<div hmi-toggle=".Run"></div>
		<div hmi-prefix=""><div hmi-graph=".Amps"></div></div>
		<div hmi-prefix=".Drive"><div hmi-momentary=".Reset"></div></div>
		<div hmi-prefix="PLC2/UDT"><div hmi-read=".New"></div></div>
	</div>
</div>
<div hmi-prefix="{{ base }}"><div hmi-read=".Unknown"></div></div>
`
	if err := os.WriteFile(filepath.Join(*screenDir, "s.html"), []byte(src), 0640); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"Bare",
		"Other/Tag",
		"PLC/Program:Main.Motor[1].Amps",
		"PLC/Program:Main.Motor[1].Drive.Reset",
		"PLC/Program:Main.Motor[1].Run",
		"PLC/Program:Main.Same",
		"PLC/Program:Main.Speed",
		"PLC2/UDT.New",
	}
	if tags, _ := scan_screens(); !slices.Equal(tags, want) {
		t.Errorf("got  %q\nwant %q", tags, want)
	}
}
