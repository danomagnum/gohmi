package main

import (
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAdminNeedsHTTPS(t *testing.T) {
	auth_server(t)
	defer func(port int, off bool) { *sslportflag, *NOHTTPS = port, off }(*sslportflag, *NOHTTPS)
	*sslportflag, *NOHTTPS = 8001, false
	server := httptest.NewServer(web_routes())
	defer server.Close()
	b := new_browser(t, server.URL)

	pages := []string{"/setup", "/login?next=%2Fedit%2Fx", "/admin/", "/admin/edit/PLC", "/edit/smoker", "/editor/element?a=b"}
	for _, path := range pages {
		b.expect(303, "https://127.0.0.1:8001"+path, "GET", path, nil)
	}
	for _, path := range []string{"/setup", "/login", "/logout", "/admin/account", "/admin/edit/PLC", "/admin/call/Test", "/editor/change", "/editor/save"} {
		b.expect(403, "", "POST", path, setup("dan", "long enough", "long enough"))
	}
	if !needs_setup() {
		t.Error("set up over http")
	}
	*NOHTTPS = true
	for _, path := range pages {
		b.expect(403, "", "GET", path, nil)
	}
}

func TestHTTPSHost(t *testing.T) {
	defer func(port int) { *sslportflag = port }(*sslportflag)
	for _, c := range []struct {
		port     int
		in, want string
	}{
		{8001, "hmi:8000", "hmi:8001"}, {8001, "hmi", "hmi:8001"}, {8001, "[::1]:8000", "[::1]:8001"}, {8001, "[::1]", "[::1]:8001"},
		{443, "hmi:80", "hmi"}, {443, "[::1]:80", "[::1]"},
	} {
		*sslportflag = c.port
		if got := https_host(c.in); got != c.want {
			t.Errorf("%s: got %s, expected %s", c.in, got, c.want)
		}
	}
}

func TestCertificate(t *testing.T) {
	defer func(old string) { *configDir = old }(*configDir)
	*configDir = t.TempDir()
	first, err := load_certificate()
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(first.Certificate[0])
	for _, name := range []string{"localhost", "127.0.0.1"} {
		if err := cert.VerifyHostname(name); err != nil {
			t.Error(err)
		}
	}
	key_file := filepath.Join(*configDir, "key.pem")
	if info, err := os.Stat(key_file); err != nil || info.Mode().Perm() != 0600 {
		t.Errorf("bad key file: %v %v", info, err)
	}

	// It has to really work for a browser that trusts it.
	server := httptest.NewUnstartedServer(http.NotFoundHandler())
	server.TLS = &tls.Config{Certificates: []tls.Certificate{first}}
	server.StartTLS()
	defer server.Close()
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	client := http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
	if resp, err := client.Get(server.URL); err != nil {
		t.Error(err)
	} else {
		resp.Body.Close()
	}

	again, err := load_certificate()
	if err != nil || string(again.Certificate[0]) != string(first.Certificate[0]) {
		t.Errorf("the certificate changed: %v", err)
	}
	// With only one of the two files nothing should be replaced.
	before, _ := os.ReadFile(key_file)
	os.Remove(filepath.Join(*configDir, "cert.crt"))
	if _, err := load_certificate(); err == nil {
		t.Error("expected an error")
	}
	if after, _ := os.ReadFile(key_file); string(after) != string(before) {
		t.Error("the key was replaced")
	}
}

func TestHistorianProxy(t *testing.T) {
	base := auth_server(t)
	var got *http.Request
	historian := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		got = req
		w.Header().Set("Set-Cookie", "a=b")
		w.Header().Set("Access-Control-Allow-Origin", "*")
	}))
	defer historian.Close()
	defer func(old string) { *screenDir = old }(*screenDir)
	*screenDir = t.TempDir()
	b := new_browser(t, base)
	b.expect(404, "", "GET", "/historian/graph", nil)
	main := `<body class="x" hmi-historian="` + historian.URL + `/">`
	os.WriteFile(filepath.Join(*screenDir, "main.html"), []byte(main), 0600)

	req, _ := http.NewRequest("GET", base+"/historian/api/data?field=A&field=B", nil)
	req.Header.Set("Cookie", cookie_name+"=secret")
	req.Header.Set("Authorization", "secret")
	resp, err := b.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 || got == nil || got.URL.String() != "/api/data?field=A&field=B" {
		t.Fatalf("got %d, asked for %v", resp.StatusCode, got)
	}
	if got.Header.Get("Cookie") != "" || got.Header.Get("Authorization") != "" {
		t.Error("the login was passed on")
	}
	if resp.Header.Get("Set-Cookie") != "" || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "sandbox") ||
		resp.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Errorf("bad headers: %v", resp.Header)
	}

	got = nil
	b.do("GET", "/historian/", nil)
	b.do("GET", "/historian/config", nil)
	b.do("POST", "/historian/graph", url.Values{})
	b.do("GET", "/historian/graph/../config", nil)
	if got != nil {
		t.Errorf("passed on %s %s", got.Method, got.URL)
	}
}
