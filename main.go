package main

import (
	"crypto/rand"
	"embed"
	"encoding/base64"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"time"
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
	mux.HandleFunc("GET /api/stream", s.stream)
	for _, p := range []string{"pair", "prepare", "check", "upload", "batch"} {
		mux.HandleFunc("POST /api/"+p, s.api)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		connect := "'self'"
		// Some browsers require an explicit WebSocket source. Limit it to
		// the IPv4 address and port in this pairing link.
		if host, port, err := net.SplitHostPort(r.Host); err == nil && net.ParseIP(host).To4() != nil {
			if _, err := strconv.ParseUint(port, 10, 16); err == nil {
				connect += " ws://" + r.Host
			}
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; connect-src "+connect+"; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		w.Header().Set("Referrer-Policy", "no-referrer")
		mux.ServeHTTP(w, r)
	})
}
func main() {
	home, err := os.UserHomeDir()
	if err != nil {
		log.Fatal(err)
	}
	folder := flag.String("folder", "", "Destination on an NTFS disk (overrides the saved folder)")
	port := flag.Int("port", 8080, "Wi-Fi port")
	loopback := flag.Bool("local", false, "Test only on this computer")
	flag.Parse()
	if *port < 1 || *port > 65535 {
		log.Fatal("Invalid port")
	}
	s := receiver{token: token()}
	config, err := os.UserConfigDir()
	if err != nil {
		log.Fatal(err)
	}
	prefs := filepath.Join(config, "Rollsend", "destination.txt")
	dir := *folder
	create := true
	if dir == "" {
		dir = filepath.Join(home, "Pictures", "Rollsend")
		if saved, e := os.ReadFile(prefs); e == nil {
			dir = string(saved)
			create = false
		} else if !os.IsNotExist(e) {
			log.Fatal(e)
		}
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		log.Fatal(err)
	}
	if create {
		err = os.MkdirAll(dir, 0700)
	}
	if err == nil {
		err = s.setFolder(dir, "")
	}
	warning := ""
	if err != nil {
		log.Printf("Cannot use %s: %v", dir, err)
		warning = "This folder is unavailable. Choose a writable folder on an NTFS drive to enable uploads."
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
	var pick folderPicker
	if runtime.GOOS == "windows" {
		pick = browseFolder
	}
	desk := s.desktop(key, urls, prefs, dir, warning, pick)
	go http.Serve(local, desk)
	address := "http://" + local.Addr().String() + key
	fmt.Printf("Rollsend | Open on this PC: %s\nPress Ctrl+C to stop.\n", address)
	if runtime.GOOS == "windows" {
		exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", address).Start()
	}
	srv := http.Server{Handler: s.handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 3 * time.Minute, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16384}
	for _, lan := range listeners[1:] {
		go srv.Serve(lan)
	}
	log.Fatal(srv.Serve(listeners[0]))
}
