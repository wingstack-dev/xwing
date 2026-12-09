package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"golang.org/x/term"
)

func rootHelpInvocation(args []string) bool {
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-o", "--output":
			i++
		case "help", "--help", "-h":
			return true
		default:
			if !strings.HasPrefix(args[i], "-o=") && !strings.HasPrefix(args[i], "--output=") {
				return false
			}
		}
	}
	return false
}

func printRootHelp(args []string) error {
	args = append([]string(nil), args...)
	for i, arg := range args {
		if arg == "help" {
			args[i] = "--help"
		}
	}
	var output string
	var help bool
	rest, err := extractFlags(args, map[string]*string{"o": &output}, map[string]*bool{"help": &help, "h": &help})
	if err != nil {
		return err
	}
	if len(rest) != 0 {
		return fmt.Errorf("root help takes no positional arguments")
	}
	if raw := writtenValue(args, "o"); raw != "" && raw != "json" && raw != "pretty" && raw != "plain" {
		return unknownModeError(raw)
	}
	if output == "" {
		output = "json"
		if term.IsTerminal(int(os.Stdout.Fd())) {
			output = "pretty"
		}
	}
	var text bytes.Buffer
	usage(&text)
	if output == "json" {
		return json.NewEncoder(os.Stdout).Encode(map[string]string{"kind": "help", "text": text.String()})
	}
	_, err = fmt.Fprint(os.Stdout, text.String())
	return err
}
