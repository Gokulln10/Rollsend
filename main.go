package main

import (
	"crypto/rand"
	"embed"
	"encoding/base64"
	"flag"
	"fmt"

	"html/template"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/skip2/go-qrcode"
)

//go:embed web/*
var assets embed.FS

func token() string {
	b := make([]byte, 24)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
func (s *receiver) handler() http.Handler {
	root, _ := fs.Sub(assets, "web")
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(root))
	for _, p := range []string{"pair", "check", "chunk"} {
		mux.HandleFunc("POST /api/"+p, s.api)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		w.Header().Set("Referrer-Policy", "no-referrer")
		mux.ServeHTTP(w, r)
	})
}
func main() {
	home, err := os.UserHomeDir()
	if err != nil {
		log.Fatal(err)
	}
	folder := flag.String("folder", filepath.Join(home, "Pictures", "Rollsend"), "Destination on an NTFS disk")
	port := flag.Int("port", 8080, "Wi-Fi port")
	loopback := flag.Bool("local", false, "Test only on this computer")
	flag.Parse()
	if *port < 1 || *port > 65535 {
		log.Fatal("Invalid port")
	}
	dir, err := filepath.Abs(*folder)
	if err != nil {
		log.Fatal(err)
	}
	s := receiver{folder: dir, state: filepath.Join(dir, ".rollsend"), token: token()}
	if err = os.MkdirAll(s.state, 0700); err != nil {
		log.Fatal(err)
	}
	hosts := []string{"127.0.0.1"}
	if !*loopback {
		hosts = nil
		ips, err := net.InterfaceAddrs()
		if err != nil {
			log.Fatal(err)
		}
		for _, a := range ips {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && n.IP.IsPrivate() {
				hosts = append(hosts, n.IP.String())
			}
		}
	}
	var urls []string
	var listeners []net.Listener
	for _, host := range hosts {
		addr := fmt.Sprintf("%s:%d", host, *port)
		lan, e := net.Listen("tcp4", addr)
		if e != nil {
			log.Print(e)
			continue
		}
		listeners = append(listeners, lan)
		urls = append(urls, "http://"+addr+"/#"+s.token)
	}
	if len(urls) == 0 {
		log.Fatal("No available private IPv4 address. Check the network and port.")
	}
	local, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	key := "/" + token()
	desk := http.NewServeMux()
	page := template.Must(template.New("desk").Parse(`<!doctype html><meta charset=utf-8><title>Rollsend · Pair</title>
 <style>body{background:#102e30;color:#f7f6ee;text-align:center;font:17px system-ui;margin:5vh auto;max-width:780px}h1{color:#bcf485;font-size:40px}article{display:inline-block;background:white;color:#102e30;padding:20px;margin:10px;border-radius:24px}img{display:block;margin:auto}small{display:block;overflow-wrap:anywhere}b{color:#bcf485}</style>
 <h1>Rollsend</h1><h2>Scan with your phone camera</h2>
 <p>Use the same trusted home network. Keep this window and the receiver running.</p>
 {{range $i,$url:=.Links}}<article><img width="260" src="{{$.Key}}/{{$i}}" alt="Pairing QR"><small>{{$url}}</small></article>{{end}}
 <p>Saving to <b>{{.Folder}}</b></p>
 <p>Anyone with the link can upload until you stop the receiver.<br>Transfers use unencrypted HTTP. Close the console to stop.</p>`))
	desk.HandleFunc("GET "+key, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		page.Execute(w, struct {
			Links       []string
			Folder, Key string
		}{urls, dir, key})
	})
	for i, url := range urls {
		png, e := qrcode.Encode(url, qrcode.Medium, 520)
		if e != nil {
			log.Fatal(e)
		}
		desk.HandleFunc(fmt.Sprintf("GET %s/%d", key, i), func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Cache-Control", "no-store")
			w.Write(png)
		})
	}
	go http.Serve(local, desk)
	address := "http://" + local.Addr().String() + key
	fmt.Printf("Rollsend | Open on this PC: %s\nSaving to %s\nPress Ctrl+C to stop.\n", address, dir)
	if runtime.GOOS == "windows" {
		exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", address).Start()
	}
	srv := http.Server{Handler: s.handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 3 * time.Minute, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16384}
	for _, lan := range listeners[1:] {
		go srv.Serve(lan)
	}
	log.Fatal(srv.Serve(listeners[0]))
}
