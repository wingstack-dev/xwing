package main

import (
	"fmt"
	"net/url"
	"strings"
)

func dashboardCheckValues(values url.Values) error {
	for key, items := range values {
		if len(items) != 1 {
			return fmt.Errorf("%s must have one value", key)
		}
		if len(items[0]) > 4096 || strings.ContainsAny(items[0], "\x00\r\n") {
			return fmt.Errorf("invalid %s", key)
		}
	}
	return nil
}

func dashboardActionArgs(values url.Values) ([]string, error) {
	if err := dashboardCheckValues(values); err != nil {
		return nil, err
	}
	action := values.Get("action")
	var args []string
	var required, optional []string
	jsonOutput := true
	switch action {
	case "create":
		args = []string{"env", "create"}
		required = []string{"name"}
		optional = []string{"ticket", "repo", "branch", "base"}
	case "rename":
		args = []string{"env", "rename"}
		required = []string{"session", "name"}
		jsonOutput = false
	case "add":
		args = []string{"env", "add"}
		required = []string{"session", "repo"}
		optional = []string{"branch", "base"}
	case "refresh", "repair", "archive", "close", "remove":
		args = []string{"env", action}
		required = []string{"session"}
	case "stop-apps":
		args = []string{"app", "stop", "--all"}
		required = []string{"session"}
	case "delete":
		if values.Get("confirmation") != "DELETE" {
			return nil, fmt.Errorf("type DELETE to confirm permanent deletion")
		}
		args = []string{"env", "delete", "--confirm=" + strings.TrimPrefix(strings.TrimSpace(values.Get("session")), "id:")}
		required = []string{"session"}
		if values.Get("discard-work") == "true" {
			args = append(args, "--discard-work")
		}
	case "gc":
		if values.Get("confirmation") != "APPLY" {
			return nil, fmt.Errorf("type APPLY to confirm archiving and deleting environments")
		}
		args = []string{"env", "gc", "--apply", "-o", "plain"}
		jsonOutput = false
	case "restore":
		args = []string{"env", "restore"}
		required = []string{"session"}
		jsonOutput = false
	case "app-start":
		args = []string{"app", "run", "--detach"}
		required = []string{"session", "repo", "command"}
		optional = []string{"profile", "name"}
	case "app-stop":
		args = []string{"app", "stop"}
		required = []string{"session", "run"}
	case "tool-install":
		args = []string{"tool", "install"}
		required = []string{"session", "repo", "tool"}
	case "tool-remove":
		args = []string{"tool", "remove"}
		required = []string{"session", "tool"}
	default:
		return nil, fmt.Errorf("unknown dashboard action %q", action)
	}
	for _, key := range required {
		value := strings.TrimSpace(values.Get(key))
		if value == "" {
			return nil, fmt.Errorf("%s requires %s", action, key)
		}
		if (action == "close" || action == "delete" || action == "stop-apps") && key == "session" && !strings.HasPrefix(value, "id:") {
			value = "id:" + value
		}
		args = append(args, "--"+key+"="+value)
	}
	for _, key := range optional {
		if value := strings.TrimSpace(values.Get(key)); value != "" {
			args = append(args, "--"+key+"="+value)
		}
	}
	if jsonOutput {
		args = append(args, "-o", "json")
	}
	return args, nil
}
