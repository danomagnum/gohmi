package main

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// The list of pages on the admin page, and adding new ones.

const (
	main_file = "main.html" // goes around every page
	menu_file = "nav.html"  // the menu, if there is one
)

type page_link struct {
	Name    string
	Unsaved bool
}

// list_pages returns the screens people look at, and the parts that other screens include.
// Files that only define macros are left out since there is nothing to see in them.
func list_pages() (pages, parts []page_link) {
	edit_mutex.Lock()
	defer edit_mutex.Unlock()
	entries, err := os.ReadDir(*screenDir)
	if err != nil {
		log.Printf("could not list the screens: %v", err)
		return nil, nil
	}
	_, used_by := scan_screens()
	for _, entry := range entries {
		file := entry.Name()
		if entry.IsDir() || filepath.Ext(file) != ".html" || strings.HasPrefix(file, ".") || file == main_file {
			continue
		}
		src, err := read_draft(file)
		if err != nil || macro_re.MatchString(src) {
			continue
		}
		_, unsaved := drafts[file]
		link := page_link{strings.TrimSuffix(file, ".html"), unsaved}
		if len(used_by[file]) > 0 {
			parts = append(parts, link)
		} else {
			pages = append(pages, link)
		}
	}
	return pages, parts
}

var macro_re = regexp.MustCompile(`\{%-?\s*macro\s`)

// has_menu is true if there is a menu that pages can be added to.
func has_menu() bool {
	src, err := read_screen(menu_file)
	return err == nil && strings.Contains(src, "</nav>")
}

var page_name_re = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 _-]{0,49}$`)

// add_page makes a new page called title, and returns the name it has in its address.
func add_page(title string, in_menu bool) (string, error) {
	title = strings.Join(strings.Fields(title), " ")
	if !page_name_re.MatchString(title) {
		return "", errors.New("Page names can have letters, numbers, spaces, - and _, up to 50 of them.")
	}
	name := strings.ToLower(strings.ReplaceAll(title, " ", "_"))

	edit_mutex.Lock()
	defer edit_mutex.Unlock()
	src, menu := "", ""
	if has_menu() {
		src = "{% include '" + menu_file + "' %}\n"
		if in_menu {
			if slices.Contains(draft_files(), menu_file) {
				return "", errors.New("The menu has unsaved changes. Save or discard those in the editor first.")
			}
			old, err := read_screen(menu_file)
			if err != nil {
				return "", err
			}
			end := strings.LastIndex(old, "</nav>")
			menu = old[:end] + fmt.Sprintf("<a href=\"/view/%s\"><button>%s</button></a>\n", name, title) + old[end:]
		}
	}

	path, err := screen_path(name + ".html")
	if err != nil {
		return "", err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if errors.Is(err, fs.ErrExist) {
		return "", fmt.Errorf("There is already a file called %s.html.", name)
	}
	if err != nil {
		return "", err
	}
	_, err = f.WriteString(src)
	if err = errors.Join(err, f.Close()); err != nil {
		os.Remove(path)
		return "", err
	}
	if menu != "" {
		if err := write_screen(menu_file, menu); err != nil {
			os.Remove(path)
			return "", err
		}
		// Undoing older changes to the menu would take the new page out again.
		undo_stack = slices.DeleteFunc(undo_stack, func(u undo_entry) bool { return u.file == menu_file })
	}
	log.Printf("editor: added %s.html", name)
	return name, nil
}

func add_page_submit(w http.ResponseWriter, req *http.Request) {
	if !*editEnabled {
		http.Error(w, "editing is turned off, start gohmi with -edit", http.StatusForbidden)
		return
	}
	if !parse_auth_form(w, req) {
		return
	}
	title := req.PostFormValue("name")
	name, err := add_page(title, req.PostFormValue("menu") != "")
	if err != nil {
		show_admin_page(w, http.StatusBadRequest, auth_page{Error: err.Error(), NewPage: title})
		return
	}
	http.Redirect(w, req, "/edit/"+name, http.StatusSeeOther)
}
