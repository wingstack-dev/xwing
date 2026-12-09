// Command build creates native development or installed binaries with checkout metadata.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/wingstack-dev/xwing/internal/buildmeta"
)

func main() {
	output := flag.String("out", "", "destination development binary")
	install := flag.Bool("install", false, "install to GOBIN")
	flag.Parse()
	if (*install && *output != "") || (!*install && *output == "") || flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: go run ./cmd/build --out <binary> | --install")
		os.Exit(2)
	}
	args := []string{"build", "-o", *output, "./cmd/xwing"}
	if *install {
		args = []string{"install", "./cmd/xwing"}
	}
	dir, err := os.Getwd()
	if err == nil {
		cmd, buildErr := buildmeta.Command(dir, args...)
		err = buildErr
		if err == nil {
			cmd.Stdout = os.Stderr
			cmd.Stderr = os.Stderr
			err = cmd.Run()
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
