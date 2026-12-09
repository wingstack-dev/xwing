package candidate

import (
	"os"
	"testing"

	"github.com/wingstack-dev/xwing/internal/processowner"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == processowner.HelperArgument {
		os.Exit(processowner.Main())
	}
	os.Exit(m.Run())
}
