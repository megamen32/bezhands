package hub

import (
	"fmt"
	"path"
	"regexp"
	"slices"
)

// The word sudo is looked for only to ask the owner before a command starts
// and not in the middle of it. It protects nothing: on the machine sudo itself
// works only for a command that the owner has allowed.

// sudoCommand finds sudo where a shell starts a program: at the beginning,
// after a separator or a keyword, and inside the text of `sh -c`.
var sudoCommand = regexp.MustCompile("(?m)(?:^|[;&|({`!]|\\b(?:then|do|else|time|exec|nohup|env|xargs|command)\\s|-[a-z]*c\\s+[\"'])\\s*(?:\\w+=\\S*\\s+)*sudo(?:\\s|$)")

// overSSH is a command for another machine: sudo in it is not ours.
var overSSH = regexp.MustCompile(`\bssh\b[^;&|\n'"]*(?:'[^']*'|"(?:[^"\\]|\\.)*")`)

func usesSudo(cmd string, argv any) bool {
	words := outputRows(argv)
	if len(words) == 0 {
		return sudoCommand.MatchString(overSSH.ReplaceAllString(cmd, "ssh"))
	}
	switch path.Base(fmt.Sprint(words[0])) {
	case "sudo":
		return true
	case "env", "nohup", "xargs", "nice", "timeout":
		return slices.ContainsFunc(words[1:], func(word any) bool { return fmt.Sprint(word) == "sudo" })
	case "sh", "bash", "dash", "zsh":
		return slices.ContainsFunc(words[1:], func(word any) bool { return usesSudo(fmt.Sprint(word), nil) })
	}
	return false
}
