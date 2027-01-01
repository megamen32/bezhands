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
func askRole(a *answers, stdout io.Writer, lang installLanguage) (string, error) {
	fmt.Fprintln(stdout, lang.text("\nWhat would you like to install?", "\nЧто установить?"))
	fmt.Fprintln(stdout, lang.text("  1) full   — hub and client on this machine", "  1) full   — хаб и клиент на этой машине"))
	fmt.Fprintln(stdout, lang.text("  2) client — connects to an existing hub", "  2) клиент — подключается к существующему хабу"))
	value, state := a.ask(stdout, lang.text("Your choice (1 or 2, q to cancel)", "Ваш выбор (1 или 2, q — отмена)"), "")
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
	lang := o.language
	scope := lang.text("in your home directory, without root", "без root, в домашней папке")
	if l.scope == "system" {
		scope = lang.text("with root privileges", "с правами root")
	}
	fmt.Fprintf(stdout, lang.text("\n=== BezHands setup ===\nInstallation mode: %s (%s)\n", "\n=== Настройка BezHands ===\nРежим установки: %s (%s)\n"), l.scope, scope)
	if o.role == "executor" {
		current := firstNonEmpty(env["HUB_URL"])
		fmt.Fprintln(stdout, lang.text("\nThe client connects to an existing hub.", "\nКлиент подключается к существующему хабу."))
		fmt.Fprintln(stdout, lang.text("Enter its address (for example, https://gptadmin.example.com) or a one-time installation link", "Укажите адрес хаба (например, https://gptadmin.example.com) или одноразовую ссылку установки,"))
		fmt.Fprintln(stdout, lang.text("provided for this device by the hub owner (https://.../bootstrap/...).", "которую владелец хаба выдал для этого устройства (https://.../bootstrap/...)."))
		for {
			value, state := a.ask(stdout, lang.text("Hub", "Хаб"), current)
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
			fmt.Fprintln(stdout, lang.text("  Enter an address starting with http:// or https://", "  Это не адрес: укажите URL с http:// или https://"))
		}
	} else {
		fmt.Fprintln(stdout, lang.text("\nfull installs both the hub and the client on this machine.", "\nfull — хаб и клиент на этой машине."))
		if !o.join {
			join, state := a.askYes(stdout, lang.text("Request admission to an existing network?", "Подать заявку в существующую сеть?"), false)
			if state != wizardDone {
				return state
			}
			o.join = join
		}
		if o.join {
			return wizardFullRequest(a, stdout, o)
		}
		public, state := a.askYes(stdout, lang.text("Should the hub be reachable over the internet?", "Нужен доступ к хабу из интернета?"), false)
		if state != wizardDone {
			return state
		}
		if public {
			for {
				value, state := a.ask(stdout, lang.text("Your public HTTPS address (reverse proxy to 127.0.0.1:", "Ваш публичный HTTPS-адрес (обратный прокси на 127.0.0.1:")+o.hubPort+")", "")
				if state != wizardDone {
					return state
				}
				if url, err := canonicalURL(value); err == nil {
					o.publicURL = url
					break
				}
				fmt.Fprintln(stdout, lang.text("  Enter an address starting with https://", "  Укажите адрес с https://"))
			}
		}
	}
	printSummary(stdout, l, env, o)
	ok, state := a.askYes(stdout, lang.text("\nInstall now?", "\nУстановить?"), true)
	if state != wizardDone {
		return state
	}
	if !ok {
		return wizardCancelled
	}
	return wizardDone
}

func wizardFullRequest(a *answers, stdout io.Writer, o *setupOptions) wizardResult {
	lang := o.language
	for o.hubURL == "" {
		value, state := a.ask(stdout, lang.text("HTTPS address of the existing hub", "HTTPS-адрес существующего хаба"), "")
		if state != wizardDone {
			return state
		}
		if origin, err := fullRequestOrigin(value); err == nil {
			o.hubURL = origin
		} else {
			fmt.Fprintln(stdout, lang.text("  Enter an HTTPS address without a path, query, or fragment.", "  Нужен HTTPS-адрес без пути, параметров и фрагмента."))
		}
	}
	for o.joinName == "" {
		value, state := a.ask(stdout, lang.text("Name this device for the network owner", "Имя этого устройства для владельца сети"), "")
		if state != wizardDone {
			return state
		}
		if fullRequestName.MatchString(value) {
			o.joinName = value
		} else {
			fmt.Fprintln(stdout, lang.text("  Use 1 to 64 lowercase letters, digits, dots, hyphens, or underscores.", "  От 1 до 64 символов: строчные латинские буквы, цифры, точки, дефисы, подчёркивания."))
		}
	}
	origin, err := fullRequestOrigin(o.hubURL)
	if err != nil || !fullRequestName.MatchString(o.joinName) {
		fmt.Fprintln(stdout, lang.text("Correct --hub-url or --name before submitting the request.", "Исправьте --hub-url или --name перед отправкой заявки."))
		return wizardFailed
	}
	fmt.Fprintf(stdout, lang.text("Request to %s as %s. This does not install or publish a hub.\n", "Заявка на %s, имя %s. Хаб не будет установлен или опубликован.\n"), origin, o.joinName)
	ok, state := a.askYes(stdout, lang.text("Submit request?", "Отправить заявку?"), false)
	if state == wizardDone && !ok {
		return wizardCancelled
	}
	return state
}

func printSummary(stdout io.Writer, l layout, env map[string]string, o *setupOptions) {
	lang := o.language
	fmt.Fprintln(stdout, lang.text("\nReview before installing:", "\nПроверьте перед установкой:"))
	if o.role == "node" {
		fmt.Fprintln(stdout, lang.text("  Role:              full — hub and client on this machine", "  Роль:              full — хаб и клиент на этой машине"))
		if o.publicURL != "" {
			fmt.Fprintf(stdout, lang.text("  Hub address:       %s (public, through your reverse proxy)\n", "  Адрес хаба:        %s (доступ из интернета через ваш обратный прокси)\n"), o.publicURL)
		} else {
			fmt.Fprintf(stdout, lang.text("  Hub address:       http://127.0.0.1:%s — local only (routes and mesh are unchanged)\n", "  Адрес хаба:        http://127.0.0.1:%s — только на этой машине (маршруты и mesh не меняются)\n"), o.hubPort)
		}
		fmt.Fprintln(stdout, lang.text("  Network:           standalone hub", "  Сеть:              отдельный хаб"))
	} else {
		fmt.Fprintln(stdout, lang.text("  Role:              client — connects to an existing hub", "  Роль:              клиент — подключается к существующему хабу"))
		if o.installLink != "" {
			fmt.Fprintln(stdout, lang.text("  Connection:        one-time link; the hub owner has already approved this device", "  Подключение:       одноразовая ссылка — владелец хаба уже одобрил устройство"))
		} else {
			fmt.Fprintf(stdout, lang.text("  Hub:               %s\n", "  Хаб:               %s\n"), o.hubURL)
			fmt.Fprintln(stdout, lang.text("  Connection:        the device requests access; the hub owner approves it", "  Подключение:       устройство запрашивает доступ, владелец хаба одобряет его"))
		}
	}
	scope := lang.text("with root privileges", "с правами root")
	if l.scope == "user" {
		scope = lang.text("without root", "без root")
	}
	fmt.Fprintf(stdout, lang.text("  Mode:              %s (%s)\n", "  Режим:             %s (%s)\n"), l.scope, scope)
	fmt.Fprintf(stdout, lang.text("  Automatic updates: %s\n", "  Автообновление:    %s\n"), map[bool]string{true: lang.text("enabled, every 6 hours", "включено, каждые 6 часов"), false: lang.text("off", "выключено")}[autoUpdateEnabled(env)])
	fmt.Fprintln(stdout, lang.text("  q cancels without making changes", "  q — отмена, ничего не изменится"))
}
