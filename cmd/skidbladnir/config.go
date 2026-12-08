package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/NielsdaWheelz/skidbladnir/internal/appdir"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/hostconfig"
)

func renderConfig(args []string, stdout, stderr io.Writer) int {
	const usage = "usage: skid config render BASE [--android-push FILE] [--agy-account FILE]"
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
		fmt.Fprintln(stdout, usage)
		return 0
	}
	if len(args) < 2 || args[0] != "render" {
		fmt.Fprintln(stderr, usage)
		return exitUsage
	}
	flags := flag.NewFlagSet("config render", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	push := flags.String("android-push", "", "")
	account := flags.String("agy-account", "", "")
	if err := flags.Parse(args[2:]); err != nil || flags.NArg() != 0 {
		fmt.Fprintln(stderr, usage)
		return exitUsage
	}
	err := func() error {
		data, config, err := hostconfig.Render(args[1], *push, *account)
		if err != nil {
			return err
		}
		if config.DefaultMachine != "" {
			state, err := appdir.State()
			if err != nil {
				return err
			}
			local, err := fleet.ReadLocal(state)
			var names []string
			if errors.Is(err, os.ErrNotExist) {
				name, err := os.Hostname()
				if err != nil {
					return err
				}
				names = []string{name}
			} else if err != nil {
				return err
			} else {
				for _, machine := range local.Machines {
					names = append(names, machine.Name)
				}
			}
			if err := config.ValidateMachines(names); err != nil {
				return err
			}
		}
		_, err = stdout.Write(data)
		return err
	}()
	if err != nil {
		fmt.Fprintf(stderr, "skid config render: %v\n", err)
		return exitFailure
	}
	return 0
}
