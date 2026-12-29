package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/nikolalohinski/gonja/v2/loaders"
)

var editEnabled = flag.Bool("edit", false, "Enable the screen editor. Using it needs https and the admin login")

func register_editor(mux *http.ServeMux) {
	mux.HandleFunc("GET /edit/{screen}", edit_page)
	mux.HandleFunc("GET /editor/element", edit_get_element)
	mux.HandleFunc("POST /editor/change", edit_change)
	mux.HandleFunc("POST /editor/undo", edit_undo)
	mux.HandleFunc("POST /editor/save", edit_save)
	mux.HandleFunc("POST /editor/discard", edit_discard)
}

// edit_mutex protects drafts and undo_stack.
var edit_mutex sync.Mutex

// draft is a changed file that hasn't been saved yet.  Only the editor sees drafts: screens being
// viewed keep using the file on disk until everything is saved.
type draft struct {
	base string // what was on disk when the first change was made
	src  string
}

var drafts = map[string]draft{}

// read_draft gets a file the way the editor should see it.
func read_draft(file string) (string, error) {
	if d, ok := drafts[file]; ok {
		return d.src, nil
	}
	return read_screen(file)
}

func set_draft(file string, src string) error {
	d, ok := drafts[file]
	if !ok {
		base, err := read_screen(file)
		if err != nil {
			return err
		}
		d.base = base
	}
	d.src = src
	if d.src == d.base {
		delete(drafts, file) // changed back to how it was
	} else {
		drafts[file] = d
	}
	return nil
}

func draft_files() []string {
	files := []string{}
	for file := range drafts {
		files = append(files, file)
	}
	slices.Sort(files)
	return files
}

type undo_entry struct {
	file          string
	before, after string
}

const undo_limit = 100

var undo_stack []undo_entry

// screen_path turns a file name from a request into a path, making sure it stays in the screen directory.
func screen_path(file string) (string, error) {
	if !filepath.IsLocal(file) || filepath.Ext(file) != ".html" {
		return "", fmt.Errorf("bad screen file name %q", file)
	}
	return filepath.Join(*screenDir, file), nil
}

func read_screen(file string) (string, error) {
	path, err := screen_path(file)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(path)
	return string(data), err
}

// write_screen replaces the file in one step so a screen being loaded never sees half of it.
func write_screen(file string, src string) error {
	path, err := screen_path(file)
	if err != nil {
		return err
	}
	return replace_file(path, []byte(src))
}

// replace_file changes a whole file at once, so that nothing ever reads half of it.
func replace_file(path string, data []byte) error {
	// Follow links so that the real file gets replaced instead of the link.
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".edit-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // does nothing once it has been renamed
	_, err = tmp.Write(data)
	err = errors.Join(err, tmp.Chmod(info.Mode().Perm()), tmp.Close())
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func source_hash(src string) string {
	sum := sha256.Sum256([]byte(src))
	return hex.EncodeToString(sum[:])
}

// edit_loader loads templates from the screen directory.
//   - With annotate set, elements are marked with where they are in the source.
//   - Files that have a draft use that, and anything in replace goes before either.
//   - The hash of every file that gets used is put in hashes.
type edit_loader struct {
	loaders.Loader
	root     string
	annotate bool
	replace  map[string]string
	hashes   map[string]string
}

// new_edit_loader needs edit_mutex to be held.
func new_edit_loader(annotate bool, replace map[string]string) (*edit_loader, error) {
	root, err := filepath.Abs(*screenDir)
	if err != nil {
		return nil, err
	}
	l, err := loaders.NewFileSystemLoader(root)
	if err != nil {
		return nil, err
	}
	sources := map[string]string{}
	for file, d := range drafts {
		sources[file] = d.src
	}
	for file, src := range replace {
		sources[file] = src
	}
	return &edit_loader{l, root, annotate, sources, map[string]string{}}, nil
}

func (l *edit_loader) Inherit(from string) (loaders.Loader, error) {
	inner, err := l.Loader.Inherit(from)
	if err != nil {
		return nil, err
	}
	return &edit_loader{inner, l.root, l.annotate, l.replace, l.hashes}, nil
}

func (l *edit_loader) Read(path string) (io.Reader, error) {
	full, err := l.Resolve(path)
	if err != nil {
		return nil, err
	}
	file, err := filepath.Rel(l.root, full)
	if err != nil {
		return nil, err
	}
	src, ok := l.replace[file]
	if !ok {
		data, err := os.ReadFile(full)
		if err != nil {
			return nil, err
		}
		src = string(data)
	}
	l.hashes[file] = source_hash(src)
	if l.annotate {
		src = annotate(src, file)
	}
	return bytes.NewReader([]byte(src)), nil
}

// ---- the page ----

type edit_page_data struct {
	Screen  string              `json:"screen"`
	Hashes  map[string]string   `json:"hashes"`  // of the source files this page was made from
	Unsaved []string            `json:"unsaved"` // files with a draft
	Tags    []string            `json:"tags"`    // tags used by any screen, for suggestions
	UsedBy  map[string][]string `json:"usedBy"`  // file -> the files that include it
}

func edit_page(w http.ResponseWriter, req *http.Request) {
	screen := req.PathValue("screen")
	edit_mutex.Lock()
	defer edit_mutex.Unlock()
	loader, err := new_edit_loader(true, nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	body, err := render_screen(loader, screen+".html")
	if err != nil {
		http.Error(w, fmt.Sprintf("could not get screen: %v", err), http.StatusNotFound)
		return
	}
	data := edit_page_data{Screen: screen, Hashes: loader.hashes, Unsaved: draft_files()}
	data.Tags, data.UsedBy = scan_screens()
	js, err := json.Marshal(data) // escapes < and > so it is safe in a script
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	write_main_page(w, screen, body+fmt.Sprintf(`
<link rel="stylesheet" href="/static/editor.css">
<script>window.HMI_EDIT = %s;</script>
<script src="/static/editor.js"></script>`, js))
}

var include_re = regexp.MustCompile(`\{%-?\s*(?:include|import|from|extends)\s+['"]([^'"]+)['"]`)

func scan_screens() ([]string, map[string][]string) {
	tags := []string{}
	used_by := map[string][]string{}
	filepath.WalkDir(*screenDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(path) != ".html" {
			return nil
		}
		file, err := filepath.Rel(*screenDir, path)
		if err != nil {
			return nil
		}
		src, err := read_draft(file)
		if err != nil {
			return nil
		}
		for _, m := range include_re.FindAllStringSubmatch(src, -1) {
			if !slices.Contains(used_by[m[1]], file) {
				used_by[m[1]] = append(used_by[m[1]], file)
			}
		}
		all, _ := parse_elements(src)
		for _, el := range all {
			for _, a := range el.attributes(src) {
				switch a.name {
				case "hmi-read", "hmi-write", "hmi-momentary", "hmi-toggle", "hmi-graph":
					tag := html.UnescapeString(a.raw)
					if tag == "" || has_template(tag) {
						continue
					}
					if strings.HasPrefix(tag, ".") {
						tag = source_prefix(src, el) + tag
					}
					if strings.HasPrefix(tag, ".") || has_template(tag) {
						continue // the rest of the prefix isn't in this file
					}
					tags = append(tags, tag)
				}
			}
		}
		return nil
	})
	slices.Sort(tags)
	return slices.Compact(tags), used_by
}

// source_prefix does the same as prefix_of in main.js: a prefix that starts with a "." goes after the one
// it is inside of.  The result still starts with a "." if this file has no complete prefix for it.
func source_prefix(src string, el *element) string {
	prefix := ""
	for ; el != nil; el = el.parent {
		for _, a := range el.attributes(src) {
			if a.name != "hmi-prefix" || a.raw == "" {
				continue
			}
			part := html.UnescapeString(a.raw)
			prefix = part + prefix
			if !strings.HasPrefix(part, ".") {
				return prefix
			}
		}
	}
	return prefix
}

// ---- one element ----

type element_info struct {
	Hash  string            `json:"hash"` // of the whole file, to notice if it changes
	Tag   string            `json:"tag"`
	Attrs map[string]string `json:"attrs"`
	// Attributes that have template code in them and can't be changed here.
	Locked       []string `json:"locked"`
	Text         *string  `json:"text"`    // nil if it has more than text in it
	Options      []option `json:"options"` // nil if it isn't a select or they can't be edited
	OptionsError string   `json:"optionsError"`
	Line         int      `json:"line"`
	Container    bool     `json:"container"` // other elements can go inside of it
}

func edit_get_element(w http.ResponseWriter, req *http.Request) {
	file := req.FormValue("file")
	start, err := strconv.Atoi(req.FormValue("start"))
	if err != nil {
		http.Error(w, "bad start", http.StatusBadRequest)
		return
	}
	edit_mutex.Lock()
	src, err := read_draft(file)
	edit_mutex.Unlock()
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	el, err := element_at(src, start)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	info := element_info{
		Hash:      source_hash(src),
		Tag:       el.tag,
		Attrs:     map[string]string{},
		Locked:    []string{},
		Line:      1 + strings.Count(src[:start], "\n"),
		Container: el.closed && slices.Contains([]string{"div", "nav", "section"}, el.tag),
	}
	for _, a := range el.attributes(src) {
		if !attr_name_re.MatchString(a.name) {
			continue
		}
		if has_template(a.raw) {
			info.Locked = append(info.Locked, a.name)
			info.Attrs[a.name] = a.raw
			continue
		}
		info.Attrs[a.name] = html.UnescapeString(a.raw)
	}
	if el.tag == "select" {
		info.Options, err = el.options(src)
		if err != nil {
			info.OptionsError = err.Error()
		}
	} else if text, ok := el.text(src); ok {
		info.Text = &text
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(info)
}

// ---- changes ----

type edit_request struct {
	Screen string `json:"screen"` // the screen being looked at, which might just include the file
	File   string `json:"file"`
	Hash   string `json:"hash"`
	Action string `json:"action"` // update, delete, move, insert or duplicate
	Start  int    `json:"start"`  // the element

	// update.  Anything left out isn't changed.
	Attrs   map[string]*string `json:"attrs"`
	Text    *string            `json:"text"`
	Options *[]option          `json:"options"`

	// move and insert
	Target int    `json:"target"` // when inserting, -1 is the end of the file
	Where  string `json:"where"`  // before, after or inside
	HTML   string `json:"html"`
}

// apply_edit makes a change to the source of a file.  It returns the new source and where the element
// that was worked on is now, or -1 if it is gone.
func apply_edit(src string, e edit_request) (string, int, error) {
	if e.Action == "insert" {
		if e.Target < 0 {
			if src != "" && !strings.HasSuffix(src, "\n") {
				src += "\n"
			}
			return src + strings.TrimSpace(e.HTML) + "\n", len(src), nil
		}
		target, err := element_at(src, e.Target)
		if err != nil {
			return "", 0, err
		}
		return insert_html(src, target, e.Where, e.HTML)
	}

	el, err := element_at(src, e.Start)
	if err != nil {
		return "", 0, err
	}
	switch e.Action {
	case "update":
		// The contents come after the start tag, so changing them first leaves the tag where it is.
		if e.Text != nil {
			if src, err = set_text(src, el, *e.Text); err != nil {
				return "", 0, err
			}
		}
		if e.Options != nil {
			if src, err = set_options(src, el, *e.Options); err != nil {
				return "", 0, err
			}
		}
		src, err = set_attributes(src, el, e.Attrs)
		return src, el.start, err
	case "delete":
		src, err = delete_element(src, el)
		return src, -1, err
	case "duplicate":
		return insert_html(src, el, "after", src[el.start:el.end])
	case "move":
		target, err := element_at(src, e.Target)
		if err != nil {
			return "", 0, err
		}
		return move_element(src, el, target, e.Where)
	}
	return "", 0, fmt.Errorf("bad action %q", e.Action)
}

// check_renders makes sure the screen being edited still works with a file's new source.
func check_renders(screen string, file string, src string) error {
	loader, err := new_edit_loader(true, map[string]string{file: src})
	if err != nil {
		return err
	}
	_, err = render_screen(loader, screen+".html")
	return err
}

// edit_json reads a request body.  Insisting on the content type keeps other web sites from
// sending changes through someone's browser.
func edit_json(w http.ResponseWriter, req *http.Request, into any) bool {
	if !strings.HasPrefix(req.Header.Get("Content-Type"), "application/json") {
		http.Error(w, "expected json", http.StatusUnsupportedMediaType)
		return false
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, 1<<20)).Decode(into); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return false
	}
	return true
}

func edit_change(w http.ResponseWriter, req *http.Request) {
	var e edit_request
	if !edit_json(w, req, &e) {
		return
	}
	edit_mutex.Lock()
	defer edit_mutex.Unlock()

	src, err := read_draft(e.File)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	if source_hash(src) != e.Hash {
		http.Error(w, e.File+" was changed by something else. Reload the page and try again.", http.StatusConflict)
		return
	}
	out, start, err := apply_edit(src, e)
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	if err := check_renders(e.Screen, e.File, out); err != nil {
		http.Error(w, "that would break the screen: "+err.Error(), http.StatusUnprocessableEntity)
		return
	}
	if out != src {
		if err := set_draft(e.File, out); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		undo_stack = append(undo_stack, undo_entry{e.File, src, out})
		if len(undo_stack) > undo_limit {
			undo_stack = undo_stack[1:]
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"file":  e.File,
		"start": start,
		"hash":  source_hash(out),
		"delta": len(out) - len(src), // how far everything after an updated element moved
	})
}

func edit_undo(w http.ResponseWriter, req *http.Request) {
	if !edit_json(w, req, &struct{}{}) {
		return
	}
	edit_mutex.Lock()
	defer edit_mutex.Unlock()
	if len(undo_stack) == 0 {
		http.Error(w, "nothing to undo", http.StatusConflict)
		return
	}
	last := undo_stack[len(undo_stack)-1]
	src, err := read_draft(last.file)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if src != last.after {
		http.Error(w, last.file+" was changed by something else since, so it can't be undone here", http.StatusConflict)
		return
	}
	if err := set_draft(last.file, last.before); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	undo_stack = undo_stack[:len(undo_stack)-1]
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"file": last.file})
}

// edit_save writes every draft to its file.
func edit_save(w http.ResponseWriter, req *http.Request) {
	if !edit_json(w, req, &struct{}{}) {
		return
	}
	edit_mutex.Lock()
	defer edit_mutex.Unlock()

	// Check all of them first so that a problem with one doesn't leave the rest half done.
	files := draft_files()
	for _, file := range files {
		on_disk, err := read_screen(file)
		if err != nil {
			http.Error(w, "nothing was saved: "+err.Error(), http.StatusInternalServerError)
			return
		}
		if on_disk != drafts[file].base {
			http.Error(w, "nothing was saved: "+file+" was changed by something else since you started editing it. "+
				"Put it back how it was, or discard the changes made here.", http.StatusConflict)
			return
		}
	}
	for _, file := range files {
		if err := write_screen(file, drafts[file].src); err != nil {
			http.Error(w, fmt.Sprintf("could not save %s: %v", file, err), http.StatusInternalServerError)
			return
		}
		delete(drafts, file)
		log.Printf("editor: saved %s", file)
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"saved": files})
}

// edit_discard drops every draft.
func edit_discard(w http.ResponseWriter, req *http.Request) {
	if !edit_json(w, req, &struct{}{}) {
		return
	}
	edit_mutex.Lock()
	defer edit_mutex.Unlock()
	clear(drafts)
	undo_stack = nil
	w.Header().Set("Content-Type", "application/json")
	io.WriteString(w, "{}")
}
