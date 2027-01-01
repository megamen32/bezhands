package main

import (
	"os"
	"strings"
)

type installLanguage bool

func selectInstallLanguage(lcAll, lcMessages, lang string) installLanguage {
	locale := firstNonEmpty(lcAll, lcMessages, lang)
	if i := strings.IndexAny(locale, "_.@-"); i != -1 {
		locale = locale[:i]
	}
	return installLanguage(strings.EqualFold(locale, "ru"))
}

func systemInstallLanguage() installLanguage {
	return selectInstallLanguage(os.Getenv("LC_ALL"), os.Getenv("LC_MESSAGES"), os.Getenv("LANG"))
}

func (language installLanguage) text(english, russian string) string {
	if language {
		return russian
	}
	return english
}

func (language installLanguage) role(role string) string {
	if role == "executor" {
		return language.text("client", "клиент")
	}
	return "full"
}
