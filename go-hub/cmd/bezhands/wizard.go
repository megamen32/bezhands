package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"
)

type wizardResult int

const (
	wizardDone wizardResult = iota
	wizardCancelled
	wizardFailed
)

// answers reads one line per question. EOF means there is no terminal to
// answer from; "q" anywhere cancels without changing anything.
type answers struct{ scanner *bufio.Scanner }

func (a *answers) ask(stdout io.Writer, prompt, fallback string) (string, wizardResult) {
	if fallback != "" {
		fmt.Fprintf(stdout, "%s [%s]: ", prompt, fallback)
	} else {
		fmt.Fprintf(stdout, "%s: ", prompt)
	}
	if !a.scanner.Scan() {
		fmt.Fprintln(stdout)
		return "", wizardFailed
	}
	value := strings.TrimSpace(a.scanner.Text())
	switch strings.ToLower(value) {
	case "":
		return fallback, wizardDone
	case "q", "quit", "exit", "выход", "отмена":
		return "", wizardCancelled
	}
	return value, wizardDone
}

func (a *answers) askYes(stdout io.Writer, prompt string, fallback bool) (bool, wizardResult) {
	hint := "y/N"
	if fallback {
		hint = "Y/n"
	}
	value, state := a.ask(stdout, prompt+" ("+hint+")", "")
	if state != wizardDone {
		return false, state
	}
	switch strings.ToLower(value) {
	case "y", "yes", "д", "да":
		return true, wizardDone
	case "n", "no", "н", "нет":
		return false, wizardDone
	}
	return fallback, wizardDone
}

// askRole is the first question, before anything is downloaded. There is no
// default: Full is never picked silently. One scanner serves every question
// so buffered input is not lost between them.
func askRole(a *answers, stdout io.Writer) (string, error) {
	fmt.Fprintln(stdout, "\nЧто установить?")
	fmt.Fprintln(stdout, "  1) Full   — Server и исполнитель на этой машине")
	fmt.Fprintln(stdout, "  2) Client — исполнитель при существующем Server")
	value, state := a.ask(stdout, "Ваш выбор (1 или 2, q — отмена)", "")
	switch {
	case state == wizardFailed:
		return "", errors.New("no answer: setup needs Full or Client; use --role")
	case state == wizardCancelled || value == "":
		return "", errCancelled
	case value == "1":
		return "node", nil
	case value == "2":
		return "executor", nil
	}
	return roleOf(value)
}

// wizard asks what the role needs, shows the summary and waits for the
// confirmation. Everything happens before the first write or download; it
// continues on the scanner askRole started.
func wizard(a *answers, stdout io.Writer, l layout, env map[string]string, o *setupOptions) wizardResult {
	scope := "без root, в домашней папке"
	if l.scope == "system" {
		scope = "с правами root"
	}
	fmt.Fprintf(stdout, "\n=== Настройка BezHands ===\nРежим установки: %s (%s)\n", l.scope, scope)
	if o.role == "executor" {
		current := firstNonEmpty(env["HUB_URL"])
		fmt.Fprintln(stdout, "\nClient работает под управлением существующего Server.")
		fmt.Fprintln(stdout, "Нужен его адрес (например, https://gptadmin.example.com) или одноразовая ссылка установки,")
		fmt.Fprintln(stdout, "которую владелец Server выдал этому устройству (https://.../bootstrap/...).")
		for {
			value, state := a.ask(stdout, "Server", current)
			if state != wizardDone {
				return state
			}
			if strings.Contains(value, "/bootstrap/") {
				o.installLink = value
				break
			}
			if hub, err := canonicalURL(value); err == nil {
				o.hubURL = hub
				break
			}
			fmt.Fprintln(stdout, "  Это не адрес: нужно http:// или https://")
		}
	} else {
		fmt.Fprintln(stdout, "\nFull: Server и исполнитель на этой машине.")
		if !o.join {
			join, state := a.askYes(stdout, "Подать заявку в существующую сеть?", false)
			if state != wizardDone {
				return state
			}
			o.join = join
		}
		if o.join {
			return wizardFullRequest(a, stdout, o)
		}
		public, state := a.askYes(stdout, "Нужен доступ к Server из Интернета?", false)
		if state != wizardDone {
			return state
		}
		if public {
			for {
				value, state := a.ask(stdout, "Ваш HTTPS-адрес перед Server (reverse-proxy на 127.0.0.1:"+o.hubPort+")", "")
				if state != wizardDone {
					return state
				}
				if url, err := canonicalURL(value); err == nil {
					o.publicURL = url
					break
				}
				fmt.Fprintln(stdout, "  Это не адрес: нужно https://")
			}
		}
	}
	printSummary(stdout, l, env, o)
	ok, state := a.askYes(stdout, "\nУстановить?", true)
	if state != wizardDone {
		return state
	}
	if !ok {
		return wizardCancelled
	}
	return wizardDone
}

func wizardFullRequest(a *answers, stdout io.Writer, o *setupOptions) wizardResult {
	for o.hubURL == "" {
		value, state := a.ask(stdout, "HTTPS-адрес существующего Server", "")
		if state != wizardDone {
			return state
		}
		if origin, err := fullRequestOrigin(value); err == nil {
			o.hubURL = origin
		} else {
			fmt.Fprintln(stdout, "  Нужен HTTPS-адрес без пути, параметров и фрагмента.")
		}
	}
	for o.joinName == "" {
		value, state := a.ask(stdout, "Имя этого устройства для владельца сети", "")
		if state != wizardDone {
			return state
		}
		if fullRequestName.MatchString(value) {
			o.joinName = value
		} else {
			fmt.Fprintln(stdout, "  От 1 до 64 символов: строчные латинские буквы, цифры, точки, дефисы, подчёркивания.")
		}
	}
	origin, err := fullRequestOrigin(o.hubURL)
	if err != nil || !fullRequestName.MatchString(o.joinName) {
		fmt.Fprintln(stdout, "Исправьте --hub-url или --name перед отправкой заявки.")
		return wizardFailed
	}
	fmt.Fprintf(stdout, "Заявка на %s, имя %s. Server не будет установлен или опубликован.\n", origin, o.joinName)
	ok, state := a.askYes(stdout, "Отправить заявку?", false)
	if state == wizardDone && !ok {
		return wizardCancelled
	}
	return state
}

func printSummary(stdout io.Writer, l layout, env map[string]string, o *setupOptions) {
	fmt.Fprintln(stdout, "\nПроверьте перед установкой:")
	if o.role == "node" {
		fmt.Fprintln(stdout, "  Роль:           Full — Server и исполнитель на этой машине")
		if o.publicURL != "" {
			fmt.Fprintf(stdout, "  Адрес Server:   %s (из Интернета, через ваш reverse-proxy)\n", o.publicURL)
		} else {
			fmt.Fprintf(stdout, "  Адрес Server:   http://127.0.0.1:%s — только эта машина, без выхода в Интернет (маршруты и mesh не меняются)\n", o.hubPort)
		}
		fmt.Fprintln(stdout, "  Сеть:           отдельный Server")
	} else {
		fmt.Fprintln(stdout, "  Роль:           Client — исполнитель при существующем Server")
		if o.installLink != "" {
			fmt.Fprintln(stdout, "  Подключение:    одноразовая ссылка — устройство заранее одобрено владельцем Server")
		} else {
			fmt.Fprintf(stdout, "  Server:         %s\n", o.hubURL)
			fmt.Fprintln(stdout, "  Подключение:    запрос на подключение — владелец одобряет устройство на Server")
		}
	}
	fmt.Fprintf(stdout, "  Режим:          %s (%s)\n", l.scope, map[bool]string{true: "без root", false: "с правами root"}[l.scope == "user"])
	fmt.Fprintf(stdout, "  Автообновление: %s\n", map[bool]string{true: "включено, каждые 6 ч", false: "выключено"}[autoUpdateEnabled(env)])
	fmt.Fprintln(stdout, "  q — отмена, ничего не изменится")
}
