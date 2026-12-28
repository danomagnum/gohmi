package main

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPages(t *testing.T) {
	base := auth_server(t)
	defer func(old string) { *screenDir, undo_stack, drafts = old, nil, map[string]draft{} }(*screenDir)
	*screenDir = t.TempDir()
	write := func(file, src string) {
		if err := os.WriteFile(filepath.Join(*screenDir, file), []byte(src), 0644); err != nil {
			t.Fatal(err)
		}
	}
	read := func(file string) string {
		data, _ := os.ReadFile(filepath.Join(*screenDir, file))
		return string(data)
	}
	names := func(links []page_link) string {
		all := []string{}
		for _, l := range links {
			all = append(all, l.Name)
		}
		return strings.Join(all, " ")
	}
	menu := "<nav>\n<a href=\"/view/shed\"><button>Shed</button></a>\n</nav>"
	write("main.html", "<body>{{ Body | safe }}</body>")
	write("nav.html", menu)
	write("shed.html", "{% include 'nav.html'%}")
	write("widgets.html", "{% macro a() -%}{%- endmacro %}")
	write("notes.txt", "")

	b := new_browser(t, base)
	form := func(name, menu string) url.Values { return url.Values{"name": {name}, "menu": {menu}} }
	b.expect(401, "", "POST", "/admin/pages", form("Sneaky", ""))
	b.expect(303, "/admin/", "POST", "/setup", setup("dan", "long enough", "long enough"))
	if pages, parts := list_pages(); names(pages) != "shed" || names(parts) != "nav" {
		t.Errorf("pages %v, parts %v", pages, parts)
	}

	undo_stack = []undo_entry{{"shed.html", "", ""}, {"nav.html", "", ""}}
	b.expect(303, "/edit/air_compressor", "POST", "/admin/pages", form(" Air  Compressor", "1"))
	b.expect(200, "", "GET", "/edit/air_compressor", nil)
	b.expect(200, "", "GET", "/view/air_compressor", nil)
	want := strings.Replace(menu, "</nav>", "<a href=\"/view/air_compressor\"><button>Air Compressor</button></a>\n</nav>", 1)
	if read("nav.html") != want || read("air_compressor.html") != "{% include 'nav.html' %}\n" {
		t.Errorf("menu %q, page %q", read("nav.html"), read("air_compressor.html"))
	}
	if len(undo_stack) != 1 || undo_stack[0].file != "shed.html" {
		t.Errorf("bad undo steps left: %v", undo_stack)
	}
	b.expect(303, "/edit/hidden", "POST", "/admin/pages", form("hidden", ""))
	for _, bad := range []string{"", " ", "Shed", "main", "../x", "a/b", ".x", "<b>", "a.html", strings.Repeat("a", 51)} {
		b.expect(400, "", "POST", "/admin/pages", form(bad, "1"))
	}
	if read("nav.html") != want || read("shed.html") != "{% include 'nav.html'%}" {
		t.Error("a refused page changed something")
	}

	// The menu can't be changed underneath an unsaved draft of it.
	set_draft("nav.html", "<nav></nav>")
	b.expect(400, "", "POST", "/admin/pages", form("later", "1"))
	if read("later.html") != "" || read("nav.html") != want {
		t.Error("changed the menu with a draft open")
	}
	clear(drafts)

	os.Remove(filepath.Join(*screenDir, "nav.html"))
	b.expect(303, "/edit/plain", "POST", "/admin/pages", form("plain", "1"))
	if read("plain.html") != "" {
		t.Error("included a menu that isn't there")
	}
	*editEnabled = false
	b.expect(403, "", "POST", "/admin/pages", form("off", ""))
	b.expect(200, "", "GET", "/admin/", nil)
}
