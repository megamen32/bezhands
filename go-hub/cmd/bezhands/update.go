package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
)

func parseUpdate(args []string) (setupOptions, error) {
	var o setupOptions
	flags := flag.NewFlagSet("update", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.BoolVar(&o.auto, "auto", false, "run by the timer or the Server: honour GPTADMIN_AUTO_UPDATE and stay quiet when current")
	flags.BoolVar(&o.force, "force", false, "reinstall even when the installed build is current")
	flags.StringVar(&o.pkgAll, "pkg-all", "", "Full release bundle")
	flags.StringVar(&o.pkgHub, "pkg-hub", "", "Full release bundle")
	flags.StringVar(&o.pkgShellmcp, "pkg-shellmcp", "", "Client release bundle")
	trigger := flags.String("trigger", "", "who asked: timer or server")
	if err := flags.Parse(args); err != nil {
		return o, errors.New("invalid update arguments (see: bezhands help)")
	}
	if flags.NArg() > 0 || (*trigger != "" && *trigger != "timer" && *trigger != "server") {
		return o, errors.New("usage: bezhands update [--auto] [--force] [--trigger timer|server]")
	}
	return o, nil
}

// cmdUpdate moves an installation to the next published release through the
// same verified pipeline as setup. The saved role decides; it is never
// asked again.
func cmdUpdate(l layout, args []string, stdout, stderr io.Writer) int {
	o, err := parseUpdate(args)
	o.language = systemInstallLanguage()
	if err != nil {
		return usageError(stderr, err)
	}
	if err := l.requireRoot(); err != nil {
		return failure(stderr, err)
	}
	env := readEnv(l.envFile())
	role := savedRole(env)
	if role == "" {
		if env["INSTALL_HUB"] != "" || env["INSTALL_SHELLMCP"] != "" {
			return pythonFallback(l, append([]string{"update"}, args...), os.Stdin, stdout, stderr)
		}
		return failure(stderr, errNotInstalled)
	}
	o.role, o.update = role, true
	if err := completeOptions(env, &o); err != nil {
		return usageError(stderr, err)
	}
	if o.auto && !autoUpdateEnabled(env) {
		fmt.Fprintln(stdout, o.language.text("Automatic updates are disabled in settings.", "Автообновление выключено в настройках."))
		return 0
	}
	installed := readBuildMarker(l.buildMarker()).BuildVersion
	if o.pkgAll == "" && o.pkgHub == "" && o.pkgShellmcp == "" && !o.force {
		version, _, err := resolveRelease(releaseRepo, installed)
		if err != nil {
			return failure(stderr, err)
		}
		if installed > 0 && version <= installed {
			fmt.Fprintf(stdout, o.language.text("Already on the latest release: v%d.\n", "Уже последняя версия: v%d.\n"), installed)
			return 0
		}
	}
	if err := installRole(l, env, &o, stdout); err != nil {
		return failure(stderr, err)
	}
	fmt.Fprintf(stdout, o.language.text("BezHands %s updated to v%d\n", "BezHands %s обновлён: v%d\n"), o.language.role(role), readBuildMarker(l.buildMarker()).BuildVersion)
	return 0
}
