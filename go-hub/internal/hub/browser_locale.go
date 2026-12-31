package hub

import (
	"html"
	"html/template"
	"io"
	"net/http"
	"strconv"
	"strings"
)

type browserLocale string

const (
	browserEnglish browserLocale = "en"
	browserRussian browserLocale = "ru"
)

func (l browserLocale) text(english, russian string) string {
	if l == browserRussian {
		return russian
	}
	return english
}

// preferredBrowserLocale negotiates only the two languages we actually serve.
func preferredBrowserLocale(header string) browserLocale {
	type preference struct {
		weight float64
		order  int
		seen   bool
	}
	choices := map[string]preference{}
	for i, item := range strings.Split(header, ",") {
		tag, parameters, _ := strings.Cut(item, ";")
		base, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(tag)), "-")
		if base != "en" && base != "ru" && base != "*" {
			continue
		}
		p := preference{weight: 1, order: i, seen: true}
		for _, parameter := range strings.Split(parameters, ";") {
			key, value, _ := strings.Cut(strings.TrimSpace(parameter), "=")
			if strings.EqualFold(strings.TrimSpace(key), "q") {
				q, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
				if err != nil || !(q >= 0 && q <= 1) {
					p.seen = false
					break
				}
				p.weight = q
			}
		}
		if old := choices[base]; p.seen && (!old.seen || p.weight > old.weight) {
			choices[base] = p
		}
	}
	english, russian := choices["en"], choices["ru"]
	if !english.seen {
		english = choices["*"]
	}
	if !russian.seen {
		russian = choices["*"]
	}
	if russian.weight > english.weight || (russian.weight > 0 && russian.weight == english.weight && russian.order < english.order) {
		return browserRussian
	}
	return browserEnglish
}

func browserLanguage(r *http.Request) browserLocale {
	return preferredBrowserLocale(strings.Join(r.Header.Values("Accept-Language"), ","))
}

// Set language metadata only on browser representations, never on protocol JSON.
func browserPageLanguage(w http.ResponseWriter, r *http.Request) browserLocale {
	lang := browserLanguage(r)
	w.Header().Add("Vary", "Accept-Language")
	w.Header().Set("Content-Language", string(lang))
	return lang
}

// bilingualBrowserTemplate parses one layout with trusted copy for each language.
// Request data is still escaped by html/template when the page is executed.
func bilingualBrowserTemplate(name string, source func(browserLocale) string) map[browserLocale]*template.Template {
	pages := make(map[browserLocale]*template.Template, 2)
	for _, lang := range []browserLocale{browserEnglish, browserRussian} {
		pages[lang] = template.Must(template.New(name).Parse(source(lang)))
	}
	return pages
}

func (s *Server) writeBrowserNotFound(w http.ResponseWriter, r *http.Request) {
	if !wantsHTML(r) {
		http.NotFound(w, r)
		return
	}
	writeBrowserError(w, r, http.StatusNotFound, "Page not found", "Страница не найдена")
}

func writeBrowserError(w http.ResponseWriter, r *http.Request, status int, english, russian string) {
	lang := browserPageLanguage(w, r)
	title := html.EscapeString(lang.text(english, russian))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, `<!doctype html><html lang="`+string(lang)+`"><meta charset="utf-8"><title>`+title+` · BezHands</title><h1>`+title+`</h1></html>`)
}
