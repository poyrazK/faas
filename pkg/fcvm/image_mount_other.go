//go:build !linux

package fcvm

import (
	"os"
	"os/exec"
)

func bindFileMount(source, target string) ([]byte, error) {
	return exec.Command("mount", "--bind", source, target).CombinedOutput()
}

func bindOpenedFile(_ *os.File, source, target string) ([]byte, error) {
	return bindFileMount(source, target)
}

func makeFileMountReadOnly(target string) ([]byte, error) {
	return exec.Command("mount", "-o", "remount,bind,ro", target).CombinedOutput()
}
