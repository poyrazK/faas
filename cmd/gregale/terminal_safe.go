package main

import (
	"io"

	"github.com/onebox-faas/faas/pkg/safetext"
)

func terminalSafe(s string) string { return safetext.Terminal(s) }

func terminalSafeLines(entry string) []string { return safetext.TerminalLines(entry) }

func printTerminalSafeLines(w io.Writer, prefix, entry string) error {
	return safetext.WriteTerminalLines(w, prefix, entry)
}
