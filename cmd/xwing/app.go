package main

import (
	"encoding/json"
	"fmt"
	"os"
)

const appHelp = `Application workflows declared in .xwing-env.yaml.

Usage:
  xwing app <command> [flags]

Commands:
  install   Prepare application dependencies
  build     Build the application
  test      Run application tests
  run       Run the application or a named command
  commands  Discover declared application commands
  list      List managed application runs
  show      Inspect one retained run
  logs      Read or follow a run's output
  stop      Stop an owned application run

Selection defaults to the current project and environment. Use --session,
--repo, or --path when selecting another checkout. Pass application arguments
after --. Use "xwing app <command> --help" for that command's flags.
`

func cmdApp(args []string) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		var output string
		var help bool
		if _, err := extractFlags(args, map[string]*string{"o": &output}, map[string]*bool{"help": &help, "h": &help}); err != nil {
			return err
		}
		if wantJSON(output) {
			return json.NewEncoder(os.Stdout).Encode(map[string]string{"kind": "help", "text": appHelp})
		}
		_, err := fmt.Fprint(os.Stdout, appHelp)
		return err
	}
	switch args[0] {
	case "install", "build", "test", "run":
		return cmdProjectAction(args[0], args[1:])
	case "commands":
		return cmdProjectCommands(args[1:])
	case "list", "show", "stop", "logs":
		return cmdApplicationRuns(args)
	default:
		return fmt.Errorf("unknown app command %q; use xwing app --help", args[0])
	}
}
