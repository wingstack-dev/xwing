// Command xwing-pipelines is this repo's local pipeline runner.
package main

import (
	"github.com/sparkwing-dev/sparkwing/sparkwing"

	_ "xwing-pipelines/jobs"
)

func main() { sparkwing.Main() }
