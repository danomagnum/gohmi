package main

import (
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

var NOHTTPS = flag.Bool("nohttps", false, "Disable https server")
var NOHTTP = flag.Bool("nohttp", false, "Disable http server")
var portflag = flag.Int("port", 8000, "Port to listen for http connections on")
var sslportflag = flag.Int("sslport", 8001, "Port to listen for https connections on")

var Admin *admin.Admin

func web_startup() {

	mux := http.NewServeMux()

	// Here we set up all the http targets and assign them to functions.
	//mux.HandleFunc("/", api_version)
	mux.HandleFunc("/read/{driver}/{tag...}", api_read)
	mux.HandleFunc("/read_multi/", api_read_multi)
	mux.HandleFunc("/write/{driver}/{tag...}", api_write)
	mux.HandleFunc("/view/{screen}", api_view)
	mux.Handle("/static/", staticFileHandler())
	mux.HandleFunc("/", home)
	if *editEnabled {
		register_editor(mux)
	}

	mux.Handle("/admin/", Admin)

	for _, d := range drivers {
		Admin.RegisterStruct(d.Name(), d)
	}

	var handler http.Handler = mux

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
		go func() {
			tls_port := fmt.Sprintf(":%v", *sslportflag)
			certFile := "cert.crt"
			keyFile := "key.pem"

			https_server := &http.Server{
				Addr:              tls_port,
				ReadHeaderTimeout: time.Minute,
				Handler:           handler,
			}
			log.Printf("Starting HTTPS server on %s", tls_port)
			err := https_server.ListenAndServeTLS(certFile, keyFile)
			if err != nil {
				log.Printf("Problem with https server. %v", err)
			}
		}()
	} else {
		log.Printf("Not starting HTTPS server (NOHTTPS = true)")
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
	http.Redirect(w, req, "/view/home", http.StatusSeeOther)
}
