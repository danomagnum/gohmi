package main

import (
	"flag"
	"fmt"
	"io"
	"net/http"
	"path/filepath"

	"github.com/nikolalohinski/gonja/v2"
	"github.com/nikolalohinski/gonja/v2/exec"
	"github.com/nikolalohinski/gonja/v2/loaders"
)

var screenDir = flag.String("screendir", "./screens", "directory where screen .html files are located")

func api_view(w http.ResponseWriter, req *http.Request) {
	screen_name := req.PathValue("screen")
	if screen_name == "" {
		// TODO: go to a home page or something
		w.WriteHeader(http.StatusNotFound)
		return
	}

	loader, err := loaders.NewFileSystemLoader(*screenDir)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	body, err := render_screen(loader, screen_name+".html")
	if err != nil {
		w.WriteHeader(http.StatusNotFound)
		io.WriteString(w, "could not get screen html file\n")
		io.WriteString(w, err.Error())
		return
	}
	write_main_page(w, screen_name, body)
}

// render_screen runs one screen's template, without the main page around it.
func render_screen(loader loaders.Loader, file string) (string, error) {
	template, err := exec.NewTemplate(file, gonja.DefaultConfig, loader, gonja.DefaultEnvironment)
	if err != nil {
		return "", err
	}
	return template.ExecuteToString(nil)
}

// write_main_page puts a rendered screen into main.html and sends it.
func write_main_page(w http.ResponseWriter, screen_name string, body string) {
	template, err := gonja.FromFile(filepath.Join(*screenDir, "main.html"))
	if err != nil {
		w.WriteHeader(http.StatusNotFound)
		io.WriteString(w, "could not get main screen html file\n")
		io.WriteString(w, err.Error())
		return
	}

	page, err := template.ExecuteToString(exec.NewContext(map[string]any{
		"Title":    screen_name,
		"title":    screen_name,
		"Body":     body,
		"screenid": screen_name,
		"editable": *editEnabled,
	}))
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprintf(w, "could not get execute main page with content\n%v", err)
		return
	}

	w.Header().Set("Content-Type", "text/html")
	io.WriteString(w, page)
}
