package processowner

import (
	"errors"
	"fmt"
	"os"
)

func cleanupError(operation string, err error) {
	if err != nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, os.ErrClosed) {
		fmt.Fprintf(os.Stderr, "xwing owner: %s: %v\n", operation, err)
	}
}
