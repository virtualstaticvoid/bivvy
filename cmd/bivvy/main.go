// Command bivvy manages lightweight Linux VMs.
package main

import (
	"os"

	"go.virtualstaticvoid.com/bivvy/internal/cli"
)

func main() { os.Exit(cli.Main()) }
