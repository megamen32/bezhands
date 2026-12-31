package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/megamen32/gptadmin/go-hub/internal/hub"
)

const manualLeaderUsage = `Запускают от root на самом узле, когда из сети с общим списком осталось одно устройство:
  gptadmin-node manual-leader             этот узел становится единственным кандидатом и ведущим
  gptadmin-node manual-leader --restore   начать возврат прежнего порядка, когда остальные вернулись
                                        (узел завершит возврат сам, когда большинство кандидатов на связи)
Параметры:
  --yes                 не спрашивать подтверждения
  --config-dir КАТАЛОГ  узел с ordered.json, когда на машине их несколько`

// manualLeaderRun lets a test read what the command decided instead of
// touching a roster.
type manualLeaderRun func(context.Context, string, bool, func(string) bool, io.Writer) error

// manualLeaderEuid is who runs the command; a test answers root.
var manualLeaderEuid = os.Geteuid

// manualLeader parses the owner's arguments and hands the node to run.
func manualLeader(args []string, run manualLeaderRun, in io.Reader, out io.Writer) error {
	var restore, yes bool
	var configDir string
	for len(args) > 0 {
		switch args[0] {
		case "--restore":
			restore = true
		case "--yes":
			yes = true
		case "--help":
			_, err := fmt.Fprintln(out, manualLeaderUsage)
			return err
		case "--config-dir":
			if len(args) < 2 || args[1] == "" {
				return errors.New(manualLeaderUsage)
			}
			configDir, args = args[1], args[1:]
		default:
			return errors.New(manualLeaderUsage)
		}
		args = args[1:]
	}
	if manualLeaderEuid() != 0 {
		return errors.New("нужен root: эту команду запускают от root на самом узле")
	}
	config, err := hub.FindManualLeaderConfig(configDir)
	if err != nil {
		return err
	}
	var ask func(string) bool
	if !yes {
		answer := bufio.NewReader(in)
		ask = func(question string) bool {
			fmt.Fprint(out, question)
			line, err := answer.ReadString('\n')
			if err != nil && line == "" {
				return false
			}
			switch strings.ToLower(strings.TrimSpace(line)) {
			case "да", "д", "yes", "y":
				return true
			}
			return false
		}
	}
	return run(context.Background(), config, restore, ask, out)
}
