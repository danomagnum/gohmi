package main

import (
	"html"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Browsers won't show an http page inside an https one, so screens opened over https get their
// historian graphs through here.  Only the graphs are passed on, not the rest of the historian.

var historian_attr = regexp.MustCompile(`<body[^>]*\shmi-historian="([^"]*)"`)

// historian_url gets the historian's address from the body tag in main.html, the same place the
// browser gets it from.
func historian_url() *url.URL {
	src, err := os.ReadFile(filepath.Join(*screenDir, "main.html"))
	if err != nil {
		return nil
	}
	found := historian_attr.FindSubmatch(src)
	if found == nil {
		return nil
	}
	u, err := url.Parse(strings.TrimRight(html.UnescapeString(string(found[1])), "/"))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil
	}
	return u
}

func register_historian(mux *http.ServeMux) {
	mux.HandleFunc("GET /historian/graph", historian_proxy)
	mux.HandleFunc("GET /historian/api/fields", historian_proxy)
	mux.HandleFunc("GET /historian/api/data", historian_proxy)
}

func historian_proxy(w http.ResponseWriter, req *http.Request) {
	target := historian_url()
	if target == nil {
		http.Error(w, "main.html has no hmi-historian address", http.StatusNotFound)
		return
	}
	proxy := httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.Out.URL.Path = strings.TrimPrefix(r.In.URL.Path, "/historian")
			r.Out.URL.RawPath = ""
			r.SetURL(target)
			// The historian has no business with our logins.
			r.Out.Header.Del("Cookie")
			r.Out.Header.Del("Authorization")
		},
		ModifyResponse: func(resp *http.Response) error {
			resp.Header.Del("Set-Cookie")
			// Keeps scripts in the graph page away from the HMI, since they now come from the same
			// address as the admin pages.
			resp.Header.Set("Content-Security-Policy", "sandbox allow-scripts")
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			log.Printf("could not reach the historian: %v", err)
			http.Error(w, "could not reach the historian", http.StatusBadGateway)
		},
	}
	proxy.ServeHTTP(w, req)
}
