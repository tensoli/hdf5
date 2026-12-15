//go:build !darwin && !linux

package cli

import "os"

func terminalSize(*os.File) (int, int) { return 0, 0 }
