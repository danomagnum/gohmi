package main

import (
	"fmt"
	"log"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/danomagnum/admin"
)

// The settings page for each driver, and the one for adding a driver.

type driver_field struct {
	Name, Label string
	Type        string // of the input
	Value       string
	Checked     bool
}

var field_labels = map[string]string{
	"DriverName": "Name",
	"IP":         "IP address",
	"Rate":       "Update rate (ms)",
}

// driver_fields lists the settings that can be shown in a form.  config is a pointer to a struct.
func driver_fields(config any) []driver_field {
	fields := []driver_field{}
	for _, f := range admin.GetNameToFieldMap(config) {
		field := driver_field{Name: f.Name, Label: field_labels[f.Name], Type: "text", Value: fmt.Sprint(f.Value)}
		if field.Label == "" {
			field.Label = f.Name
		}
		switch v := f.Value.(type) {
		case string:
		case bool:
			field.Type, field.Checked = "checkbox", v
		case time.Duration:
			field.Type, field.Value = "number", strconv.FormatInt(v.Milliseconds(), 10)
		case int:
			field.Type = "number"
		default:
			continue
		}
		fields = append(fields, field)
	}
	return fields
}

// read_fields puts what was typed into config, and returns what is wrong with it or nothing.
func read_fields(config any, form url.Values) string {
	for _, f := range driver_fields(config) {
		to := reflect.ValueOf(config).Elem().FieldByName(f.Name)
		value := strings.TrimSpace(form.Get(f.Name))
		switch {
		case f.Type == "checkbox":
			to.SetBool(value != "")
			continue
		case value == "":
			return f.Label + " can't be empty."
		case f.Type == "text":
			to.SetString(value)
			continue
		}
		n, err := strconv.ParseInt(value, 10, 32)
		if err != nil || n < 1 {
			return f.Label + " has to be a whole number above 0."
		}
		if to.Type() == reflect.TypeFor[time.Duration]() {
			n *= int64(time.Millisecond)
		}
		to.SetInt(n)
	}
	return ""
}

// typed_fields has what was sent in place of the current settings, so a mistake can be corrected.
func typed_fields(config any, form url.Values) []driver_field {
	fields := driver_fields(config)
	for i := range fields {
		fields[i].Value = form.Get(fields[i].Name)
		fields[i].Checked = fields[i].Value != ""
	}
	return fields
}

func driver_names() []string {
	drivers_mutex.RLock()
	defer drivers_mutex.RUnlock()
	return slices.Sorted(maps.Keys(drivers))
}

// pages_using lists the screen files with tags from this driver.
func pages_using(driver string) []string {
	files, err := filepath.Glob(filepath.Join(*screenDir, "*.html"))
	if err != nil {
		log.Printf("could not list the screens: %v", err)
	}
	using := []string{}
	for _, file := range files {
		src, err := os.ReadFile(file)
		if err == nil && (strings.Contains(string(src), `"`+driver+"/") || strings.Contains(string(src), `'`+driver+"/")) {
			using = append(using, strings.TrimSuffix(filepath.Base(file), ".html"))
		}
	}
	return using
}

func show_driver_page(w http.ResponseWriter, status int, name string, d loaded_driver, page auth_page) {
	page.Title, page.Action, page.Status = name, "/admin/edit/"+url.PathEscape(name), d.Status()
	page.UsedBy = strings.Join(pages_using(name), ", ")
	if page.Fields == nil {
		page.Fields = driver_fields(d.Config())
	}
	show_auth_page(w, "driver.html", status, page)
}

func driver_page(w http.ResponseWriter, req *http.Request) {
	name := req.PathValue("name")
	d, ok := get_driver(name)
	if !ok {
		http.NotFound(w, req)
		return
	}
	page := auth_page{}
	if req.URL.Query().Has("saved") {
		page.Message = "Saved, and the driver was restarted with these settings."
	}
	show_driver_page(w, http.StatusOK, name, d, page)
}

func driver_submit(w http.ResponseWriter, req *http.Request) {
	name := req.PathValue("name")
	d, ok := get_driver(name)
	if !ok {
		http.NotFound(w, req)
		return
	}
	if !parse_auth_form(w, req) {
		return
	}
	config := d.Config()
	problem, new_name := read_fields(config, req.PostForm), ""
	if problem == "" {
		var err error
		if new_name, err = save_driver(d.kind, name, config); err != nil {
			problem = err.Error()
		}
	}
	if problem != "" {
		if new_name != "" { // it was saved anyway
			name = new_name
			d, _ = get_driver(name)
		}
		show_driver_page(w, http.StatusBadRequest, name, d,
			auth_page{Error: problem, Fields: typed_fields(d.Config(), req.PostForm)})
		return
	}
	http.Redirect(w, req, "/admin/edit/"+url.PathEscape(new_name)+"?saved", http.StatusSeeOther)
}

func find_kind(dir string) *driver_kind {
	for _, kind := range driver_kinds {
		if kind.Dir == dir {
			return kind
		}
	}
	return nil
}

func show_new_driver_page(w http.ResponseWriter, status int, kind *driver_kind, page auth_page) {
	page.Title, page.Action = "New "+kind.Title+" driver", "/admin/new/"+kind.Dir
	if page.Fields == nil {
		page.Fields = driver_fields(kind.Blank())
	}
	show_auth_page(w, "driver.html", status, page)
}

func new_driver_page(w http.ResponseWriter, req *http.Request) {
	kind := find_kind(req.PathValue("kind"))
	if kind == nil {
		http.NotFound(w, req)
		return
	}
	show_new_driver_page(w, http.StatusOK, kind, auth_page{})
}

func new_driver_submit(w http.ResponseWriter, req *http.Request) {
	kind := find_kind(req.PathValue("kind"))
	if kind == nil {
		http.NotFound(w, req)
		return
	}
	if !parse_auth_form(w, req) {
		return
	}
	config := kind.Blank()
	problem, name := read_fields(config, req.PostForm), ""
	if problem == "" {
		var err error
		if name, err = save_driver(kind, "", config); err != nil {
			problem = err.Error()
		}
	}
	if name != "" && problem != "" { // it exists now, so go on from its own page
		d, _ := get_driver(name)
		show_driver_page(w, http.StatusInternalServerError, name, d, auth_page{Error: problem})
		return
	}
	if problem != "" {
		show_new_driver_page(w, http.StatusBadRequest, kind,
			auth_page{Error: problem, Fields: typed_fields(config, req.PostForm)})
		return
	}
	http.Redirect(w, req, "/admin/edit/"+url.PathEscape(name)+"?saved", http.StatusSeeOther)
}
