package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// load_certificate gets the certificate for https from cert.crt and key.pem in the config directory.
// If neither is there it makes a self-signed one.
func load_certificate() (tls.Certificate, error) {
	cert_file, key_file := filepath.Join(*configDir, "cert.crt"), filepath.Join(*configDir, "key.pem")
	if missing(cert_file) && missing(key_file) {
		if err := make_certificate(cert_file, key_file); err != nil {
			return tls.Certificate{}, fmt.Errorf("could not make a certificate: %w", err)
		}
		log.Printf("Made a self-signed certificate, %s", cert_file)
	}
	return tls.LoadX509KeyPair(cert_file, key_file)
}

func missing(file string) bool {
	_, err := os.Stat(file)
	return errors.Is(err, fs.ErrNotExist)
}

func make_certificate(cert_file, key_file string) error {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return err
	}
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "gohmi"},
		NotBefore:             time.Now().Add(-24 * time.Hour), // in case a clock is a bit off
		NotAfter:              time.Now().AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{"localhost"},
	}
	if host, err := os.Hostname(); err == nil && host != "localhost" {
		template.DNSNames = append(template.DNSNames, host)
		if !strings.Contains(host, ".") {
			template.DNSNames = append(template.DNSNames, host+".local")
		}
	}
	addrs, _ := net.InterfaceAddrs()
	for _, addr := range addrs {
		if ip, ok := addr.(*net.IPNet); ok && !ip.IP.IsLinkLocalUnicast() {
			template.IPAddresses = append(template.IPAddresses, ip.IP)
		}
	}

	cert_der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return err
	}
	key_der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	if err := write_new(key_file, 0600, &pem.Block{Type: "PRIVATE KEY", Bytes: key_der}); err != nil {
		return err
	}
	if err := write_new(cert_file, 0644, &pem.Block{Type: "CERTIFICATE", Bytes: cert_der}); err != nil {
		os.Remove(key_file) // so that the next start tries again
		return err
	}
	return nil
}

// write_new never replaces a file, and doesn't leave half of one behind.
func write_new(file string, mode os.FileMode, block *pem.Block) error {
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if err := errors.Join(pem.Encode(f, block), f.Close()); err != nil {
		os.Remove(file)
		return err
	}
	return nil
}

// https_only moves pages opened over http to https.  Anything else sent over http is refused: moving
// that would be too late, since a password in it has already been on the network.
func https_only(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.TLS != nil {
			next.ServeHTTP(w, req)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if *NOHTTPS {
			http.Error(w, "This page needs https, which is turned off. Start gohmi without -nohttps to use it.", http.StatusForbidden)
			return
		}
		if req.Method != http.MethodGet {
			http.Error(w, "This only works over https.", http.StatusForbidden)
			return
		}
		http.Redirect(w, req, "https://"+https_host(req.Host)+req.URL.RequestURI(), http.StatusSeeOther)
	})
}

// https_host changes the port in a Host header to the one https uses.
func https_host(host string) string {
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	host = strings.Trim(host, "[]")
	if *sslportflag != 443 {
		return net.JoinHostPort(host, fmt.Sprint(*sslportflag))
	}
	if strings.Contains(host, ":") {
		return "[" + host + "]"
	}
	return host
}
