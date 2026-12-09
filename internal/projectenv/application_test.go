package projectenv

import (
	"encoding/json"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const applicationManifest = `project: frontend
profiles: [local, prod]
commands:
  run:
    argv: [next, dev]
variables:
  PORT: {secret: false}
  API_URL: {secret: false}
  HOST: {secret: false}
app:
  ports:
    http: {preferred: 3000, env: PORT}
  env:
    HOST: "127.0.0.1"
    API_URL: {project: backend, port: http, value: url}
`

func TestApplicationRoundTripsAndOnlyEnablesSelectedProfiles(t *testing.T) {
	project, err := OpenSnapshot(t.TempDir(), "local", []byte(applicationManifest))
	if err != nil {
		t.Fatal(err)
	}
	if !project.AppEnabled() {
		t.Fatal("default local application disabled")
	}
	project.Profile = "prod"
	if project.AppEnabled() {
		t.Fatal("application changed production profile")
	}
	for _, format := range []string{"yaml", "json"} {
		var data []byte
		if format == "yaml" {
			data, err = yaml.Marshal(project.Manifest)
		} else {
			data, err = json.Marshal(project.Manifest)
		}
		if err != nil {
			t.Fatal(err)
		}
		var manifest Manifest
		if format == "yaml" {
			err = yaml.Unmarshal(data, &manifest)
		} else {
			err = json.Unmarshal(data, &manifest)
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := Validate(manifest); err != nil {
			t.Fatal(err)
		}
		if manifest.App.Env["HOST"].Literal == nil || *manifest.App.Env["HOST"].Literal != "127.0.0.1" || manifest.App.Env["API_URL"].Project != "backend" {
			t.Fatalf("%s lost binding form: %+v", format, manifest.App)
		}
	}
}

func TestApplicationRejectsInvalidBindings(t *testing.T) {
	cases := map[string]string{
		"secret port":            strings.Replace(applicationManifest, "PORT: {secret: false}", "PORT: {secret: true}", 1),
		"undeclared binding":     strings.Replace(applicationManifest, "    HOST: \"127.0.0.1\"", "    OTHER: \"127.0.0.1\"", 1),
		"invalid preferred":      strings.Replace(applicationManifest, "preferred: 3000", "preferred: 65536", 1),
		"duplicate binding":      strings.Replace(applicationManifest, "    HOST: \"127.0.0.1\"", "    PORT: \"3000\"", 1),
		"unknown field":          strings.Replace(applicationManifest, "value: url", "value: url, command: bad", 1),
		"numeric literal":        strings.Replace(applicationManifest, "\"127.0.0.1\"", "123", 1),
		"unsupported projection": strings.Replace(applicationManifest, "value: url", "value: arbitrary", 1),
		"missing local port":     strings.Replace(applicationManifest, "project: backend, port: http", "port: absent", 1),
		"unknown profile":        strings.Replace(applicationManifest, "app:\n", "app:\n  profiles: [missing]\n", 1),
		"no run":                 strings.Replace(applicationManifest, "  run:\n", "  test:\n", 1),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := OpenSnapshot(t.TempDir(), "local", []byte(data)); err == nil {
				t.Fatal("invalid application accepted")
			}
		})
	}
}
