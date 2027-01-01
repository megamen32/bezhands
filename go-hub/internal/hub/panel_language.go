package hub

import (
	_ "embed"
	"encoding/json"
	"net/http"
	"strings"

	"golang.org/x/text/language"
)

//go:embed panelcopy/en.json
var panelEnglishJSON []byte

//go:embed panelcopy/ru.json
var panelRussianJSON []byte

var panelEnglish = decodePanelCopy(panelEnglishJSON)
var panelRussian = decodePanelCopy(panelRussianJSON)

const panelLanguageCookie = "bezhands_panel_language"

func decodePanelCopy(data []byte) map[string]string {
	var copy map[string]string
	if err := json.Unmarshal(data, &copy); err != nil {
		panic(err)
	}
	return copy
}

func choosePanelLanguage(saved, accepted string) string {
	switch saved {
	case "ru", "en":
		return saved
	}
	tags, _, _ := language.ParseAcceptLanguage(accepted)
	for _, tag := range tags {
		base, _ := tag.Base()
		switch base.String() {
		case "ru":
			return "ru"
		case "en":
			return "en"
		}
	}
	return "en"
}

func panelRequestLanguage(r *http.Request) string {
	var saved string
	if cookie, err := r.Cookie(panelLanguageCookie); err == nil {
		saved = cookie.Value
	}
	return choosePanelLanguage(saved, r.Header.Get("Accept-Language"))
}

func panelText(lang, key string) string {
	if lang == "ru" && panelRussian[key] != "" {
		return panelRussian[key]
	}
	return panelEnglish[key]
}

// Browser pages outside the admin panel follow the request, not the
// admin panel's saved language preference.
type browserLanguage string

func requestBrowserLanguage(r *http.Request) browserLanguage {
	return browserLanguage(choosePanelLanguage("", strings.Join(r.Header.Values("Accept-Language"), ",")))
}

func (lang browserLanguage) text(english, russian string) string {
	if lang == "ru" {
		return russian
	}
	return english
}

func (lang browserLanguage) setHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Language", string(lang))
	w.Header().Add("Vary", "Accept-Language")
}
