package main

import (
	"fmt"
	"io"
)

func writeDashboardUpdateNotice(w io.Writer, destination string) {
	receipt, err := readServeReceipt(serveRoot())
	if err != nil {
		return
	}
	handle, err := openServeProcess(receipt)
	if err != nil || handle == nil {
		return
	}
	defer handle.close()
	installed := serveBuild(destination)
	if installed.SHA256 == "" || installed.SHA256 == receipt.Build.SHA256 {
		return
	}
	if alive, err := handle.alive(); err == nil && alive {
		fmt.Fprintf(w, "xwing: dashboard (pid %d) still runs its previous binary; run xwing serve restart to use %s\n", receipt.PID, destination)
	}
}
