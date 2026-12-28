package main

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/danomagnum/admin"
)

// The settings page for each driver.  The admin package keeps the settings and applies changes to
// them, but its own pages aren't used so that these look like the rest of the admin pages.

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

func driver_fields(item any) []driver_field {
	fields := []driver_field{}
	for _, f := range admin.GetNameToFieldMap(item) {
		field := driver_field{Name: f.Name, Label: field_labels[f.Name], Type: "text", Value: fmt.Sprint(f.Value)}
		if field.Label == "" {
			field.Label = f.Name
		}
		switch v := f.Value.(type) {
		case bool:
			field.Type, field.Checked = "checkbox", v
		case time.Duration:
			// main.go tells the admin package that durations are in ms.
			field.Type, field.Value = "number", strconv.FormatInt(v.Milliseconds(), 10)
		case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
			field.Type = "number"
		}
		fields = append(fields, field)
	}
	return fields
}

// typed_fields has what was sent in place of the current settings, so a mistake can be corrected.
func typed_fields(req *http.Request, item any) []driver_field {
	fields := driver_fields(item)
	for i := range fields {
		sent := req.PostForm[fields[i].Name]
		fields[i].Value = req.PostForm.Get(fields[i].Name)
		fields[i].Checked = slices.Contains(sent, "true")
	}
	return fields
}

func show_driver_page(w http.ResponseWriter, status int, name string, item any, page auth_page) {
	page.Driver = name
	if page.Fields == nil {
		page.Fields = driver_fields(item)
	}
	if s, ok := item.(admin.StatusIndicating); ok {
		page.Status = s.Status()
	}
	show_auth_page(w, "driver.html", status, page)
}

func driver_page(w http.ResponseWriter, req *http.Request) {
	name := req.PathValue("name")
	item, ok := Admin.Structs[name]
	if !ok {
		http.NotFound(w, req)
		return
	}
	page := auth_page{}
	if req.URL.Query().Has("saved") {
		page.Message = "Settings changed."
	}
	show_driver_page(w, http.StatusOK, name, item, page)
}

func driver_submit(w http.ResponseWriter, req *http.Request) {
	name := req.PathValue("name")
	item, ok := Admin.Structs[name]
	if !ok {
		http.NotFound(w, req)
		return
	}
	if !parse_auth_form(w, req) {
		return
	}
	// The admin package only logs problems and then carries on with what it has, so check first.
	for _, f := range driver_fields(item) {
		value := strings.TrimSpace(req.PostFormValue(f.Name))
		problem := ""
		if f.Type != "checkbox" && value == "" {
			problem = f.Label + " can't be empty."
		} else if n, err := strconv.ParseFloat(value, 64); f.Type == "number" && (err != nil || !(n > 0)) {
			problem = f.Label + " has to be a number above 0."
		} else if taken, exists := Admin.Structs[value]; f.Name == "DriverName" && exists && taken != item {
			problem = "There is already a driver called " + value + "."
		}
		if problem != "" {
			show_driver_page(w, http.StatusBadRequest, name, item, auth_page{Error: problem, Fields: typed_fields(req, item)})
			return
		}
		if f.Type != "checkbox" {
			req.PostForm.Set(f.Name, value)
		}
	}

	Admin.Edit(w, req, item)

	for key, other := range Admin.Structs { // it might have been renamed
		if other == item {
			name = key
		}
	}
	for _, f := range driver_fields(item) {
		if f.Type != "checkbox" && f.Value != req.PostForm.Get(f.Name) {
			show_driver_page(w, http.StatusBadRequest, name, item, auth_page{
				Error: "The driver didn't accept these settings. The reason is in gohmi's log.", Fields: typed_fields(req, item)})
			return
		}
	}
	http.Redirect(w, req, "/admin/edit/"+url.PathEscape(name)+"?saved", http.StatusSeeOther)
}

// admin_call runs one of the buttons on the admin page.
func admin_call(w http.ResponseWriter, req *http.Request) {
	name := req.PathValue("name")
	f, ok := Admin.Funcs[name]
	if !ok {
		http.NotFound(w, req)
		return
	}
	f()
	next := "/admin/"
	if _, ok := Admin.Structs[name]; ok { // the "New ... Driver" buttons make one with their own name
		next = "/admin/edit/" + url.PathEscape(name)
	}
	http.Redirect(w, req, next, http.StatusSeeOther)
}
