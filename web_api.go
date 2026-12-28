package main

import (
	"crypto/tls"
	"embed"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/danomagnum/admin"
)

//go:embed static/*
var staticFiles embed.FS

var NOHTTPS = flag.Bool("nohttps", false, "Disable https server. The admin and edit pages only work over https")
var NOHTTP = flag.Bool("nohttp", false, "Disable http server")
var portflag = flag.Int("port", 8000, "Port to listen for http connections on")
var sslportflag = flag.Int("sslport", 8001, "Port to listen for https connections on")

var Admin *admin.Admin

// web_routes sets up all the http targets and assigns them to functions.
func web_routes() http.Handler {
	mux := http.NewServeMux()

	//mux.HandleFunc("/", api_version)
	mux.HandleFunc("/read/{driver}/{tag...}", api_read)
	mux.HandleFunc("/read_multi/", api_read_multi)
	mux.HandleFunc("/write/{driver}/{tag...}", api_write)
	mux.HandleFunc("/view/{screen}", api_view)
	mux.Handle("/static/", staticFileHandler())
	mux.HandleFunc("/", home)
	register_auth(mux)
	register_historian(mux)
	if *editEnabled {
		editor := http.NewServeMux()
		register_editor(editor)
		mux.Handle("/edit/", admin_only(editor))
		mux.Handle("/editor/", admin_only(editor))
	}
	return mux
}

func web_startup() {
	load_account()

	for _, d := range drivers {
		Admin.RegisterStruct(d.Name(), d)
	}

	handler := web_routes()

	if *basicHTTPAuthEnabled {

		a := basicHTTPAuth{
			User: *basicUser,
			Pass: *basicPass,
		}
		handler = a.Handler(handler)
	}

	if !*NOHTTP {
		port := fmt.Sprintf(":%v", *portflag)
		// And finally this starts the server
		go func() {
			http_server := &http.Server{
				Addr:              port,
				ReadHeaderTimeout: time.Minute,
				Handler:           handler,
			}
			err := http_server.ListenAndServe()
			if err != nil {
				log.Printf("Problem with http server. %v", err)
			}
		}()
	} else {
		log.Printf("Not starting HTTP server (NOHTTP = true)")
	}

	if !*NOHTTPS {
		cert, err := load_certificate()
		if err != nil {
			log.Printf("Not starting HTTPS server, so the admin and edit pages won't work: %v", err)
			return
		}
		go func() {
			tls_port := fmt.Sprintf(":%v", *sslportflag)
			https_server := &http.Server{
				Addr:              tls_port,
				ReadHeaderTimeout: time.Minute,
				Handler:           handler,
				TLSConfig:         &tls.Config{Certificates: []tls.Certificate{cert}},
			}
			log.Printf("Starting HTTPS server on %s", tls_port)
			err := https_server.ListenAndServeTLS("", "")
			if err != nil {
				log.Printf("Problem with https server. %v", err)
			}
		}()
	} else {
		log.Printf("Not starting HTTPS server (NOHTTPS = true). The admin and edit pages won't work without it")
	}

}

var staticDir = flag.String("staticdir", "./static", "directory where static files are located")

func staticFileHandler() http.Handler {
	embedded := http.FileServerFS(staticFiles)
	disk := http.StripPrefix("/static/", http.FileServer(http.Dir(*staticDir)))

	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		path := strings.TrimPrefix(req.URL.Path, "/static/")
		if path == req.URL.Path {
			http.NotFound(w, req)
			return
		}

		if _, err := fs.Stat(staticFiles, "static/"+path); err == nil {
			embedded.ServeHTTP(w, req)
			return
		}

		disk.ServeHTTP(w, req)
	})
}

func home(w http.ResponseWriter, req *http.Request) {
	if needs_setup() {
		http.Redirect(w, req, "/setup", http.StatusSeeOther)
		return
	}
	http.Redirect(w, req, "/view/home", http.StatusSeeOther)
}
