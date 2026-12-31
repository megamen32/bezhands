package main

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"time"
)

const repo = "megamen32/bezhands"

type site struct {
	files fs.FS
	http  *http.Client
}

func locale(cookie, accept string) string {
	switch cookie {
	case "ru", "en", "cn":
		return cookie
	}
	best, weight := "en", 0.0
	for _, item := range strings.Split(strings.ToLower(accept), ",") {
		parts := strings.Split(item, ";")
		lang := strings.SplitN(strings.TrimSpace(parts[0]), "-", 2)[0]
		q := 1.0
		for _, param := range parts[1:] {
			if value := strings.TrimSpace(param); strings.HasPrefix(value, "q=") {
				q, _ = strconv.ParseFloat(value[2:], 64)
				break
			}
		}
		switch lang {
		case "ru", "be", "kk":
			lang = "ru"
		case "zh":
			lang = "cn"
		case "en":
		default:
			continue
		}
		if q > weight {
			best, weight = lang, q
		}
	}
	return best
}

func (s site) file(w http.ResponseWriter, r *http.Request, name, typ string, status int) bool {
	if !fs.ValidPath(name) {
		return false
	}
	f, err := s.files.Open(name)
	if err != nil {
		return false
	}
	defer f.Close()
	info, err := f.Stat()
	content, seekable := f.(io.ReadSeeker)
	if err != nil || !info.Mode().IsRegular() || !seekable {
		return false
	}
	if typ == "" {
		typ = mime.TypeByExtension(path.Ext(name))
	}
	if typ != "" {
		w.Header().Set("Content-Type", typ)
	}
	if status == http.StatusNotFound {
		w.WriteHeader(status)
		if r.Method == http.MethodGet {
			_, _ = io.Copy(w, f)
		}
		return true
	}
	http.ServeContent(w, r, name, info.ModTime(), content)
	return true
}

func (s site) bootstrap(w http.ResponseWriter, r *http.Request) {
	target := "https://raw.githubusercontent.com/" + repo + "/main/deploy" + r.URL.Path
	up, err := http.NewRequestWithContext(r.Context(), r.Method, target, nil)
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	response, err := s.http.Do(up)
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	defer response.Body.Close()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(response.StatusCode)
	if r.Method == http.MethodGet {
		_, _ = io.Copy(w, response.Body)
	}
}

func (s site) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	rel := strings.TrimPrefix(p, "/")
	h := w.Header()
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		h.Set("Allow", "GET, HEAD")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	escaped := r.URL.EscapedPath()
	canonical := strings.TrimRight(escaped, "/")
	for strings.Contains(canonical, "//") {
		canonical = strings.ReplaceAll(canonical, "//", "/")
	}
	if canonical == "" {
		canonical = "/"
	}
	if canonical != escaped {
		if r.URL.RawQuery != "" {
			canonical += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, canonical, http.StatusPermanentRedirect)
		return
	}
	if p != "/" && !fs.ValidPath(rel) {
		http.NotFound(w, r)
		return
	}
	switch p {
	case "/api":
		h.Set("Content-Type", "application/json;charset=utf-8")
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, `{"message":"Hello, world!"}`)
		}
		return
	case "/install.sh", "/install_win.ps1":
		s.bootstrap(w, r)
		return
	case "/og-image.png":
		http.Redirect(w, r, "/og/ru.png", http.StatusTemporaryRedirect)
		return
	case "/sitemap.xml":
		h.Set("Cache-Control", "public, max-age=0, must-revalidate")
		if s.file(w, r, "sitemap.xml", "application/xml", 200) {
			return
		}
	case "/mcp-bridge.user.js":
		h.Set("Access-Control-Allow-Origin", "*")
	}
	if strings.HasPrefix(p, "/download/") {
		s.download(w, r)
		return
	}
	if strings.HasPrefix(p, "/_next/static/") {
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
		if s.file(w, r, rel, "", 200) {
			return
		}
		h.Del("Cache-Control")
	}
	if p != "/" && s.file(w, r, "public/"+rel, "", 200) {
		return
	}
	h.Add("Vary", "RSC, Next-Router-State-Tree, Next-Router-Prefetch, Next-Router-Segment-Prefetch")
	name := "pages/" + rel
	if p == "/" {
		cookie, _ := r.Cookie("bezhands_locale")
		var remembered string
		if cookie != nil {
			remembered = cookie.Value
		}
		name = "entry/" + locale(remembered, r.Header.Get("Accept-Language"))
		h.Add("Vary", "Cookie, Accept-Language")
		h.Set("Cache-Control", "private, no-store")
	} else {
		h.Set("Cache-Control", "public, max-age=0, must-revalidate")
	}
	if strings.HasPrefix(rel, "_") {
		name = ""
	}
	if name != "" {
		if r.Header.Get("RSC") == "1" {
			segment := strings.TrimPrefix(r.Header.Get("Next-Router-Segment-Prefetch"), "/")
			if segment != "" && fs.ValidPath(segment) {
				if s.file(w, r, name+".segments/"+segment+".segment.rsc", "text/x-component", 200) {
					return
				}
				if p != "/" {
					w.WriteHeader(http.StatusNoContent)
					return
				}
			}
			if s.file(w, r, name+".rsc", "text/x-component", 200) {
				return
			}
		} else if s.file(w, r, name+".html", "text/html; charset=utf-8", 200) {
			return
		}
	}
	h.Set("Cache-Control", "no-store")
	if !s.file(w, r, "404.html", "text/html; charset=utf-8", 404) {
		http.NotFound(w, r)
	}
}

func main() {
	if len(os.Args) != 3 {
		log.Fatal("usage: website LISTEN_ADDRESS STATIC_DIRECTORY")
	}
	files := os.DirFS(os.Args[2])
	for _, essential := range []string{"entry/en.html", "entry/ru.html", "entry/cn.html", "sitemap.xml", "public/codex-mcp-mac.sh"} {
		if _, err := fs.Stat(files, essential); err != nil {
			log.Fatal(err)
		}
	}
	s := site{files, &http.Client{Timeout: 10 * time.Second}}
	server := &http.Server{Addr: os.Args[1], Handler: s, ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 25 * time.Second}
	log.Fatal(server.ListenAndServe())
}

func fetch(ctx context.Context, client *http.Client, url string, max int64) ([]byte, int, error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, 0, err
	}
	r.Header.Set("User-Agent", "BezHands-website")
	response, err := client.Do(r)
	if err != nil {
		return nil, 0, err
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		return nil, response.StatusCode, fmt.Errorf("upstream HTTP %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, max+1))
	if int64(len(body)) > max {
		return nil, 200, fmt.Errorf("upstream response exceeds %d bytes", max)
	}
	return body, 200, err
}
