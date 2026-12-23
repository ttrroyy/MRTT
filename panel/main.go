// SPDX-License-Identifier: GPL-3.0-only

// mrtt-panel is a REST API and a web page for managing MRTT servers. It is
// installed on a VPS with panel/install.sh; see panel/README.md.
package main

import (
	"compress/gzip"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"embed"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

var version = "dev" // set by scripts/build-panel.sh

// Installers, server binaries and fonts, put here by scripts/build-panel.sh.
//
//go:embed all:assets
var embeddedAssets embed.FS

//go:embed web
var webFiles embed.FS

//go:embed openapi.json
var openAPI []byte

var assetFiles fs.FS = embeddedAssets

func asset(name string) ([]byte, error) {
	if data, err := fs.ReadFile(assetFiles, "assets/"+name); err == nil {
		return data, nil
	}
	file, err := assetFiles.Open("assets/" + name + ".gz")
	if err != nil {
		return nil, failure(500, "asset_missing", "Эта сборка панели без файла "+name+". Соберите её через scripts/build-panel.sh")
	}
	defer file.Close()
	reader, err := gzip.NewReader(file)
	if err != nil {
		return nil, err
	}
	return io.ReadAll(reader)
}

func usage() {
	fmt.Fprint(os.Stderr, `mrtt-panel — API и веб-панель MRTT

  mrtt-panel serve [-listen 127.0.0.1:56010] [-tls]
  mrtt-panel token create ИМЯ [full|read]
  mrtt-panel token list
  mrtt-panel token revoke ID
  mrtt-panel add-local [ВНЕШНИЙ_IP]
  mrtt-panel fingerprint
  mrtt-panel version

Каталог данных: -data (по умолчанию /etc/mrtt-panel), перед командой.
`)
	os.Exit(2)
}

func main() {
	log.SetFlags(0) // journald adds the time
	data := flag.String("data", "/etc/mrtt-panel", "каталог данных")
	flag.Usage = usage
	flag.Parse()
	if flag.NArg() == 0 {
		usage()
	}
	if flag.Arg(0) == "version" {
		fmt.Println(version)
		return
	}
	if err := os.MkdirAll(*data, 0700); err != nil {
		log.Fatal(err)
	}
	if err := execute(newPanel(*data), flag.Arg(0), flag.Args()[1:]); err != nil {
		log.Fatal(err)
	}
}

func execute(p *panel, name string, arguments []string) error {
	argument := func(index int, fallback string) string {
		if index < len(arguments) {
			return arguments[index]
		}
		return fallback
	}
	switch name {
	case "serve":
		return serve(p, arguments)
	case "fingerprint":
		certificate, err := loadCertificate(p.store.dir)
		if err != nil {
			return err
		}
		fmt.Println(certificatePrint(certificate))
		return nil
	case "add-local":
		local, host := true, argument(0, "")
		server, err := p.addServer(context.Background(), serverInput{Local: &local, Host: &host})
		if err != nil {
			return err
		}
		if connected, err := p.connect(context.Background(), server.ID); err == nil {
			fmt.Printf("Найден MRTT на этом VPS: UDP %d, API %d\n", connected.Port, connected.APIPort)
		} else {
			fmt.Println("MRTT на этом VPS пока не установлен: его можно поставить из панели")
		}
		return nil
	case "token":
		switch argument(0, "") {
		case "create":
			_, secret, err := p.store.createToken(argument(1, ""), argument(2, "full"))
			if err == nil {
				fmt.Println(secret)
			}
			return err
		case "list":
			tokens, err := p.store.tokens()
			for _, token := range tokens {
				fmt.Printf("%s  %-4s  %s  %s\n", token.ID, token.Scope, time.Unix(token.Created, 0).Format("2006-01-02"), token.Name)
			}
			return err
		case "revoke":
			return p.store.revokeToken(argument(1, ""))
		}
	}
	usage()
	return nil
}

func serve(p *panel, arguments []string) error {
	flags := flag.NewFlagSet("serve", flag.ExitOnError)
	listen := flags.String("listen", "127.0.0.1:56010", "адрес и порт")
	useTLS := flags.Bool("tls", false, "HTTPS с собственным сертификатом")
	flags.Parse(arguments)
	host, _, err := net.SplitHostPort(*listen)
	if err != nil {
		return err
	}
	if address := net.ParseIP(host); !*useTLS && host != "localhost" && (address == nil || !address.IsLoopback()) {
		return errors.New("без -tls панель слушает только 127.0.0.1: ключ доступа нельзя передавать открыто")
	}
	if runtime.GOOS == "linux" && os.Geteuid() != 0 {
		return errors.New("панели нужны права root")
	}
	server := &http.Server{Addr: *listen, Handler: p.handler(), ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 64 << 10, ErrorLog: log.New(io.Discard, "", 0)}
	if *useTLS {
		certificate, err := loadCertificate(p.store.dir)
		if err != nil {
			return err
		}
		server.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{certificate}}
	}
	stop, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer cancel()
	failed := make(chan error, 1)
	go func() {
		if *useTLS {
			failed <- server.ListenAndServeTLS("", "")
		} else {
			failed <- server.ListenAndServe()
		}
	}()
	log.Printf("Панель MRTT %s: %s, HTTPS: %v", version, *listen, *useTLS)
	select {
	case err := <-failed:
		return err
	case <-stop.Done():
	}
	// A stopped installation rolls back; give it and running requests time.
	p.jobs.stop("")
	finish, cancelFinish := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancelFinish()
	server.Shutdown(finish)
	idle := make(chan struct{})
	go func() {
		p.jobs.wait.Wait()
		close(idle)
	}()
	select {
	case <-idle:
	case <-finish.Done():
	}
	return nil
}

func (p *panel) handler() http.Handler {
	a := &api{panel: p, mux: http.NewServeMux(), gate: &gate{store: p.store, sessions: map[string]session{}}}
	a.routes()
	web, err := fs.Sub(webFiles, "web")
	if err != nil {
		panic(err)
	}
	a.mux.HandleFunc("GET /fonts/{name}", func(w http.ResponseWriter, r *http.Request) {
		data, err := asset(r.PathValue("name"))
		if err != nil || !strings.HasSuffix(r.PathValue("name"), ".ttf") {
			http.NotFound(w, r) // the page falls back to a system font
			return
		}
		w.Header().Set("Content-Type", "font/ttf")
		w.Header().Set("Cache-Control", "public, max-age=604800")
		w.Write(data)
	})
	files := http.FileServerFS(web)
	a.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		files.ServeHTTP(w, r)
	})
	// Requests other sites make a browser send are refused here.
	protected := http.NewCrossOriginProtection().Handler(a.mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := w.Header()
		header.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; "+
			"connect-src 'self'; img-src 'self' https://flagcdn.com; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("Referrer-Policy", "no-referrer")
		header.Set("X-Robots-Tag", "noindex")
		protected.ServeHTTP(w, r)
	})
}

func certificatePrint(certificate tls.Certificate) string {
	digest := sha256.Sum256(certificate.Certificate[0])
	return strings.TrimSuffix(strings.ToUpper(fmt.Sprintf("% x", digest)), " ")
}

// loadCertificate makes a certificate on the first start. Its owner can put a
// real one in cert.pem and key.pem.
func loadCertificate(dir string) (tls.Certificate, error) {
	certPath, keyPath := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if _, err := os.Stat(certPath); err == nil {
		return tls.LoadX509KeyPair(certPath, keyPath)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		return tls.Certificate{}, err
	}
	template := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "mrtt-panel"}, DNSNames: []string{"localhost"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(10, 0, 0),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	if address := net.ParseIP(publicAddress()); address != nil {
		template.IPAddresses = []net.IP{address}
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return tls.Certificate{}, err
	}
	if err := writePrivateFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})); err != nil {
		return tls.Certificate{}, err
	}
	if err := writePrivateFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})); err != nil {
		return tls.Certificate{}, err
	}
	return tls.LoadX509KeyPair(certPath, keyPath)
}
