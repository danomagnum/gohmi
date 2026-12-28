package main

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// The admin pages and the screen editor need a login.  There is one account, kept in admin.json in the
// config directory.  Until that exists, the setup page asks for the user name and password to use.
//
// Viewing screens and reading and writing tags don't need a login, and work over http too.

//go:embed templates/*
var template_files embed.FS

var auth_templates = template.Must(template.ParseFS(template_files, "templates/*.html"))

type admin_account struct {
	User       string `json:"user"`
	Salt       []byte `json:"salt"`
	Hash       []byte `json:"hash"` // PBKDF2 with SHA-256
	Iterations int    `json:"iterations"`
}

const (
	hash_iterations = 600_000
	min_password    = 8
	max_password    = 1000
	session_idle    = 12 * time.Hour // logged out after this long without using an admin page
)

// failed_login_delay is how long each wrong password holds up the next try.
var failed_login_delay = time.Second

var auth_mutex sync.Mutex // protects account and sessions
var account *admin_account
var sessions = map[string]time.Time{} // hash of the cookie -> when it runs out

// login_mutex is held while a password is checked, so they can only be guessed one at a time.
var login_mutex sync.Mutex

func account_path() string {
	return filepath.Join(*configDir, "admin.json")
}

// load_account has to be called before the web server starts.
func load_account() {
	auth_mutex.Lock()
	defer auth_mutex.Unlock()
	account = nil
	data, err := os.ReadFile(account_path())
	if errors.Is(err, fs.ErrNotExist) {
		log.Printf("No admin account yet. Open the HMI in a browser to set the user name and password.")
		return
	}
	loaded := &admin_account{}
	if err == nil {
		err = json.Unmarshal(data, loaded)
	}
	if err == nil && (loaded.User == "" || len(loaded.Salt) == 0 || len(loaded.Hash) != sha256.Size || loaded.Iterations < 1) {
		err = errors.New("something is missing from it")
	}
	if err != nil {
		// Going back to setup here would let anyone take over, so nobody can log in instead.
		log.Printf("Can't use %s, so logging in won't work: %v", account_path(), err)
		loaded = &admin_account{}
	}
	account = loaded
}

func new_account(user, password string) (*admin_account, error) {
	a := &admin_account{User: user, Salt: make([]byte, 16), Iterations: hash_iterations}
	if _, err := rand.Read(a.Salt); err != nil {
		return nil, err
	}
	var err error
	a.Hash, err = pbkdf2.Key(sha256.New, password, a.Salt, a.Iterations, sha256.Size)
	return a, err
}

func (a *admin_account) matches(user, password string) bool {
	if len(a.Hash) != sha256.Size {
		return false
	}
	hash, err := pbkdf2.Key(sha256.New, password, a.Salt, a.Iterations, sha256.Size)
	if err != nil {
		return false
	}
	// Both are always checked so the time taken doesn't give away which one was wrong.
	user_ok := subtle.ConstantTimeCompare([]byte(user), []byte(a.User))
	return user_ok&subtle.ConstantTimeCompare(hash, a.Hash) == 1
}

func (a *admin_account) save() error {
	data, err := json.MarshalIndent(a, "", "\t")
	if err != nil {
		return err
	}
	// CreateTemp makes a file that only this user can read.
	tmp, err := os.CreateTemp(*configDir, ".admin-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // does nothing once it has been renamed
	_, err = tmp.Write(data)
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), account_path())
}

func needs_setup() bool {
	auth_mutex.Lock()
	defer auth_mutex.Unlock()
	return account == nil
}

// check_password slows down guessing by making everyone wait after a wrong one.
func check_password(user, password string) bool {
	login_mutex.Lock()
	defer login_mutex.Unlock()
	auth_mutex.Lock()
	a := account
	auth_mutex.Unlock()
	if a != nil && len(password) <= max_password && a.matches(user, password) {
		return true
	}
	time.Sleep(failed_login_delay)
	return false
}

// The prefix makes browsers refuse this cookie unless it was set over https by this host.
const cookie_name = "__Host-gohmi"

func session_key(token string) string {
	sum := sha256.Sum256([]byte(token))
	return string(sum[:])
}

func set_session_cookie(w http.ResponseWriter, token string, max_age int) {
	http.SetCookie(w, &http.Cookie{
		Name:     cookie_name,
		Value:    token,
		Path:     "/",
		MaxAge:   max_age,
		HttpOnly: true,
		Secure:   true,
		// Not strict, because browsers count the http screens as another site.  Links from those to the
		// editor should find the login.
		SameSite: http.SameSiteLaxMode,
	})
}

// start_session logs this browser in.  auth_mutex has to be held.
func start_session(w http.ResponseWriter) error {
	token := make([]byte, 32)
	if _, err := rand.Read(token); err != nil {
		return err
	}
	now := time.Now()
	maps.DeleteFunc(sessions, func(_ string, until time.Time) bool { return now.After(until) })
	text := hex.EncodeToString(token)
	sessions[session_key(text)] = now.Add(session_idle)
	set_session_cookie(w, text, 0)
	return nil
}

func logged_in(req *http.Request) bool {
	cookie, err := req.Cookie(cookie_name)
	if err != nil {
		return false
	}
	auth_mutex.Lock()
	defer auth_mutex.Unlock()
	key, now := session_key(cookie.Value), time.Now()
	until, ok := sessions[key]
	if !ok || now.After(until) {
		delete(sessions, key)
		return false
	}
	sessions[key] = now.Add(session_idle)
	return true
}

// same_origin is false for requests that some other web site made the browser send.
func same_origin(req *http.Request) bool {
	if req.Method == http.MethodGet || req.Method == http.MethodHead {
		return true
	}
	origin := req.Header.Get("Origin")
	if origin == "" {
		return true // not from a browser
	}
	u, err := url.Parse(origin)
	return err == nil && u.Scheme == "https" && u.Host == req.Host
}

// admin_only sends anyone who isn't logged in to the login page.
func admin_only(next http.Handler) http.Handler {
	return https_only(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !same_origin(req) {
			http.Error(w, "request came from another site", http.StatusForbidden)
			return
		}
		if logged_in(req) {
			next.ServeHTTP(w, req)
			return
		}
		if req.Method != http.MethodGet || strings.HasPrefix(req.URL.Path, "/editor/") {
			http.Error(w, "You have been logged out. Log in at /login in another tab, then try again.", http.StatusUnauthorized)
			return
		}
		http.Redirect(w, req, "/login?next="+url.QueryEscape(req.URL.RequestURI()), http.StatusSeeOther)
	}))
}

// post_only is for things that must not happen just from following a link.
func post_only(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodPost {
			http.Error(w, "use the button on the admin page", http.StatusMethodNotAllowed)
			return
		}
		next.ServeHTTP(w, req)
	})
}

// local_path makes sure that a login can't be used to send someone to another site.
func local_path(next string) string {
	u, err := url.Parse(next)
	if err != nil || u.Scheme != "" || u.Host != "" || !strings.HasPrefix(next, "/") ||
		strings.HasPrefix(next, "//") || strings.Contains(next, "\\") {
		return "/admin/"
	}
	return next
}

func register_auth(mux *http.ServeMux) {
	mux.Handle("GET /setup", https_only(http.HandlerFunc(setup_page)))
	mux.Handle("POST /setup", https_only(http.HandlerFunc(setup_submit)))
	mux.Handle("GET /login", https_only(http.HandlerFunc(login_page)))
	mux.Handle("POST /login", https_only(http.HandlerFunc(login_submit)))
	mux.Handle("POST /logout", admin_only(http.HandlerFunc(logout)))
	mux.Handle("GET /admin/{$}", admin_only(http.HandlerFunc(admin_page)))
	mux.Handle("POST /admin/account", admin_only(http.HandlerFunc(account_submit)))
	mux.Handle("POST /admin/pages", admin_only(http.HandlerFunc(add_page_submit)))
	mux.Handle("GET /admin/edit/{name}", admin_only(http.HandlerFunc(driver_page)))
	mux.Handle("POST /admin/edit/{name}", admin_only(http.HandlerFunc(driver_submit)))
	mux.Handle("/admin/call/{name}", admin_only(post_only(http.HandlerFunc(admin_call))))
	mux.Handle("/admin/", admin_only(http.NotFoundHandler()))
}

type auth_page struct {
	Error, Message string
	User           string
	Next           string
	MinPassword    int
	Drivers, Funcs []string
	Driver, Status string
	Fields         []driver_field
	Pages, Parts   []page_link
	CanEdit        bool
	HasMenu        bool
	NewPage        string // what was typed as the name
}

func show_auth_page(w http.ResponseWriter, name string, status int, page auth_page) {
	page.MinPassword = min_password
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := auth_templates.ExecuteTemplate(w, name, page); err != nil {
		log.Printf("problem with %s: %v", name, err)
	}
}

// parse_auth_form also turns away forms that were sent from another site.
func parse_auth_form(w http.ResponseWriter, req *http.Request) bool {
	if !same_origin(req) {
		http.Error(w, "request came from another site", http.StatusForbidden)
		return false
	}
	req.Body = http.MaxBytesReader(w, req.Body, 1<<16)
	if err := req.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return false
	}
	return true
}

// check_new_password returns what is wrong with a new password, or nothing.
func check_new_password(password, again string) string {
	switch {
	case password != again:
		return "The passwords don't match."
	case len([]rune(password)) < min_password:
		return fmt.Sprintf("The password needs at least %d characters.", min_password)
	case len(password) > max_password:
		return "The password is too long."
	}
	return ""
}

func setup_page(w http.ResponseWriter, req *http.Request) {
	if !needs_setup() {
		http.Redirect(w, req, "/admin/", http.StatusSeeOther)
		return
	}
	show_auth_page(w, "setup.html", http.StatusOK, auth_page{User: "admin"})
}

func setup_submit(w http.ResponseWriter, req *http.Request) {
	if !parse_auth_form(w, req) {
		return
	}
	if !needs_setup() {
		http.Redirect(w, req, "/login", http.StatusSeeOther)
		return
	}
	user, password := strings.TrimSpace(req.PostFormValue("user")), req.PostFormValue("password")
	problem := check_new_password(password, req.PostFormValue("again"))
	if user == "" {
		problem = "Enter a user name."
	}
	if problem != "" {
		show_auth_page(w, "setup.html", http.StatusBadRequest, auth_page{User: user, Error: problem})
		return
	}
	a, err := new_account(user, password)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	auth_mutex.Lock()
	defer auth_mutex.Unlock()
	if account != nil { // somebody else was faster
		http.Redirect(w, req, "/login", http.StatusSeeOther)
		return
	}
	if err := a.save(); err != nil {
		show_auth_page(w, "setup.html", http.StatusInternalServerError,
			auth_page{User: user, Error: "Could not save the account: " + err.Error()})
		return
	}
	account = a
	log.Printf("Admin account set up from %s", req.RemoteAddr)
	if err := start_session(w); err != nil {
		log.Printf("could not log in: %v", err)
	}
	http.Redirect(w, req, "/admin/", http.StatusSeeOther)
}

func login_page(w http.ResponseWriter, req *http.Request) {
	next := local_path(req.URL.Query().Get("next"))
	switch {
	case needs_setup():
		http.Redirect(w, req, "/setup", http.StatusSeeOther)
	case logged_in(req):
		http.Redirect(w, req, next, http.StatusSeeOther)
	default:
		show_auth_page(w, "login.html", http.StatusOK, auth_page{Next: next})
	}
}

func login_submit(w http.ResponseWriter, req *http.Request) {
	if !parse_auth_form(w, req) {
		return
	}
	next, user := local_path(req.PostFormValue("next")), strings.TrimSpace(req.PostFormValue("user"))
	if !check_password(user, req.PostFormValue("password")) {
		log.Printf("Failed login from %s", req.RemoteAddr)
		show_auth_page(w, "login.html", http.StatusUnauthorized,
			auth_page{User: user, Next: next, Error: "Wrong user name or password."})
		return
	}
	auth_mutex.Lock()
	err := start_session(w)
	auth_mutex.Unlock()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, req, next, http.StatusSeeOther)
}

func logout(w http.ResponseWriter, req *http.Request) {
	if cookie, err := req.Cookie(cookie_name); err == nil {
		auth_mutex.Lock()
		delete(sessions, session_key(cookie.Value))
		auth_mutex.Unlock()
	}
	set_session_cookie(w, "", -1)
	http.Redirect(w, req, "/", http.StatusSeeOther)
}

func show_admin_page(w http.ResponseWriter, status int, page auth_page) {
	auth_mutex.Lock()
	page.User = account.User
	auth_mutex.Unlock()
	page.CanEdit, page.HasMenu = *editEnabled, has_menu()
	page.Pages, page.Parts = list_pages()
	page.Drivers = slices.Sorted(maps.Keys(Admin.Structs))
	page.Funcs = slices.Sorted(maps.Keys(Admin.Funcs))
	show_auth_page(w, "admin.html", status, page)
}

func admin_page(w http.ResponseWriter, req *http.Request) {
	page := auth_page{}
	if req.URL.Query().Has("saved") {
		page.Message = "Login saved. Any other browsers have been logged out."
	}
	show_admin_page(w, http.StatusOK, page)
}

// account_submit changes the user name, the password or both.
func account_submit(w http.ResponseWriter, req *http.Request) {
	if !parse_auth_form(w, req) {
		return
	}
	auth_mutex.Lock()
	current := account
	auth_mutex.Unlock()

	user, password := strings.TrimSpace(req.PostFormValue("user")), req.PostFormValue("password")
	problem := ""
	if password != "" || req.PostFormValue("again") != "" {
		problem = check_new_password(password, req.PostFormValue("again"))
	}
	if user == "" {
		problem = "Enter a user name."
	}
	if problem == "" && !check_password(current.User, req.PostFormValue("current")) {
		problem = "The current password is wrong."
	}
	if problem != "" {
		show_admin_page(w, http.StatusBadRequest, auth_page{Error: problem})
		return
	}
	if password == "" {
		password = req.PostFormValue("current")
	}
	a, err := new_account(user, password)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	auth_mutex.Lock()
	if account != current {
		err = errors.New("it was just changed from somewhere else")
	} else {
		err = a.save()
	}
	if err == nil {
		account = a
		clear(sessions)
		err = start_session(w)
	}
	auth_mutex.Unlock()
	if err != nil {
		show_admin_page(w, http.StatusInternalServerError, auth_page{Error: "Could not save the login: " + err.Error()})
		return
	}
	log.Printf("Admin login changed from %s", req.RemoteAddr)
	http.Redirect(w, req, "/admin/?saved", http.StatusSeeOther)
}
