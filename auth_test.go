package main

import (
	"crypto/tls"
	"errors"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

type test_browser struct {
	t *testing.T
	*http.Client
	base string
}

func new_browser(t *testing.T, base string) *test_browser {
	jar, _ := cookiejar.New(nil)
	return &test_browser{t, &http.Client{
		Transport:     &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}},
		Jar:           jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, base}
}

// do returns the status and where it redirects to.  form can be nil.
func (b *test_browser) do(method, path string, form url.Values, headers ...string) (int, string) {
	b.t.Helper()
	req, err := http.NewRequest(method, b.base+path, strings.NewReader(form.Encode()))
	if err != nil {
		b.t.Fatal(err)
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := b.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode, resp.Header.Get("Location")
}

func (b *test_browser) expect(code int, location, method, path string, form url.Values, headers ...string) {
	b.t.Helper()
	got, to := b.do(method, path, form, headers...)
	if got != code || to != location {
		b.t.Errorf("%s %s: got %d %q, expected %d %q", method, path, got, to, code, location)
	}
}

func auth_server(t *testing.T) string {
	old_dir, old_edit, old_kinds, old_delay := *configDir, *editEnabled, driver_kinds, failed_login_delay
	t.Cleanup(func() {
		*configDir, *editEnabled, driver_kinds, failed_login_delay = old_dir, old_edit, old_kinds, old_delay
		account = nil
		clear(sessions)
	})
	*configDir, *editEnabled, failed_login_delay = t.TempDir(), true, 0
	load_account()
	server := httptest.NewTLSServer(web_routes())
	t.Cleanup(server.Close)
	return server.URL
}

func login(user, password string) url.Values {
	return url.Values{"user": {user}, "password": {password}, "next": {"/edit/x"}}
}

func setup(user, password, again string) url.Values {
	return url.Values{"user": {user}, "password": {password}, "again": {again}}
}

func TestAdminNeedsLogin(t *testing.T) {
	base := auth_server(t)
	called := false
	driver_kinds = []*driver_kind{{"test", "Test", func() any { return &struct{ DriverName string }{} },
		func(any) (Driver, error) { called = true; return nil, errors.New("just a test") }}}
	driver := url.Values{"DriverName": {"x"}}

	check := func(b *test_browser) {
		t.Helper()
		for _, path := range []string{"/admin/", "/admin/edit/PLC", "/admin/new/test", "/admin/static/ace.js", "/edit/smoker"} {
			b.expect(303, "/login?next="+url.QueryEscape(path), "GET", path, nil)
		}
		b.expect(401, "", "GET", "/editor/element", nil)
		for _, path := range []string{"/admin/", "/admin/account", "/admin/edit/PLC", "/admin/new/test", "/logout",
			"/edit/smoker", "/editor/change", "/editor/undo", "/editor/save", "/editor/discard"} {
			b.expect(401, "", "POST", path, driver)
		}
		if called {
			t.Error("a driver was made without a login")
		}
	}

	b := new_browser(t, base)
	check(b) // before there is an account
	b.expect(303, "/setup", "GET", "/", nil)
	b.expect(303, "/setup", "GET", "/login", nil)
	b.expect(303, "/setup", "GET", "/", nil)
	b.expect(401, "", "POST", "/login", login("", ""))
	b.expect(400, "", "POST", "/setup", setup("dan", "short", "short"))
	b.expect(400, "", "POST", "/setup", setup("dan", "long enough", "different"))
	b.expect(400, "", "POST", "/setup", setup(" ", "long enough", "long enough"))
	b.expect(403, "", "POST", "/setup", setup("dan", "long enough", "long enough"), "Origin", "http://elsewhere")
	b.expect(303, "/admin/", "POST", "/setup", setup("dan", "long enough", "long enough"), "Origin", base)
	b.expect(200, "", "GET", "/admin/", nil)
	b.expect(403, "", "POST", "/admin/new/test", driver, "Origin", "http://elsewhere")
	b.expect(403, "", "POST", "/admin/new/test", driver, "Origin", strings.Replace(base, "https:", "http:", 1))
	b.expect(200, "", "GET", "/admin/new/test", nil)
	if called {
		t.Error("another site made a driver")
	}
	b.expect(400, "", "POST", "/admin/new/test", driver, "Origin", base)
	if !called {
		t.Error("no driver was made")
	}
	called = false
	b.expect(303, "/view/home", "GET", "/", nil)

	other := new_browser(t, base)
	check(other) // someone else still isn't logged in
	other.expect(303, "/admin/", "GET", "/setup", nil)
	other.expect(303, "/login", "POST", "/setup", setup("evil", "long enough", "long enough"))
	other.expect(401, "", "POST", "/login", login("dan", "wrong"))
	other.expect(401, "", "POST", "/login", login("evil", "long enough"))
	other.expect(303, "/edit/x", "POST", "/login", login("dan", "long enough"))
	other.expect(200, "", "GET", "/admin/", nil)

	// Changing the login needs the current password and logs everybody else out.
	change := url.Values{"user": {"daniel"}, "password": {"a new password"}, "again": {"a new password"}, "current": {"wrong"}}
	b.expect(400, "", "POST", "/admin/account", change)
	change.Set("current", "long enough")
	b.expect(303, "/admin/?saved", "POST", "/admin/account", change)
	b.expect(200, "", "GET", "/admin/", nil)
	check(other)
	other.expect(401, "", "POST", "/login", login("dan", "long enough"))
	// Changing just the name keeps the password.
	b.expect(303, "/admin/?saved", "POST", "/admin/account", url.Values{"user": {"dan"}, "current": {"a new password"}})

	b.expect(303, "/", "POST", "/logout", url.Values{})
	check(b)

	// It has to survive a restart, and the file must not give the password away.
	data, err := os.ReadFile(account_path())
	if err != nil || strings.Contains(string(data), "password\"") || strings.Contains(string(data), "a new password") {
		t.Errorf("bad account file: %v %s", err, data)
	}
	if info, _ := os.Stat(account_path()); info.Mode().Perm() != 0600 {
		t.Errorf("other users can read the account file: %v", info.Mode())
	}
	load_account()
	b.expect(303, "/edit/x", "POST", "/login", login("dan", "a new password"))
	for key := range sessions {
		sessions[key] = time.Now().Add(-time.Second)
	}
	check(b) // logged out for being idle
}

func TestDamagedAccount(t *testing.T) {
	base := auth_server(t)
	for _, data := range []string{"", "{}", "null", `{"user":"dan"}`} {
		os.WriteFile(account_path(), []byte(data), 0600)
		load_account()
		b := new_browser(t, base)
		b.expect(303, "/admin/", "GET", "/setup", nil)
		b.expect(303, "/login", "POST", "/setup", setup("evil", "long enough", "long enough"))
		b.expect(401, "", "POST", "/login", login("dan", ""))
		b.expect(401, "", "POST", "/login", login("", ""))
	}
}

func TestLocalPath(t *testing.T) {
	for next, want := range map[string]string{
		"/edit/smoker": "/edit/smoker", "/edit/a?b=c": "/edit/a?b=c",
		"": "/admin/", "//evil.com": "/admin/", "/\\evil.com": "/admin/", "http://evil.com": "/admin/",
		"javascript:alert(1)": "/admin/", "edit": "/admin/", "/\t/evil.com": "/admin/",
	} {
		if got := local_path(next); got != want {
			t.Errorf("%q: got %q, expected %q", next, got, want)
		}
	}
}
