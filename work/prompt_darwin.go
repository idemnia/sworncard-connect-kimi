//go:build darwin

package main

import (
	"bytes"
	"errors"
	"io"
	"os/exec"
	"strings"
)

const patServiceEndpoint = "https://connect.sworncard.ru/mcp"

var errPATPromptCanceled = errors.New("SwornCard credential entry canceled")

// promptPAT asks macOS to present its native secure-text dialog. The PAT travels
// only on osascript's stdout pipe; it is never placed in arguments or environment.
func promptPAT() (string, error) {
	const script = `
try
	set response to text returned of (display dialog "Введите личный PAT SwornCard для Kimi Work. Сервер: ` + patServiceEndpoint + `" default answer "" with hidden answer buttons {"Отмена", "Сохранить"} default button "Сохранить" cancel button "Отмена" with title "SwornCard для Kimi Work")
	return response
on error number -128
	error number -128
end try
`

	cmd := exec.Command("/usr/bin/osascript", "-e", script)
	var output bytes.Buffer
	cmd.Stdout = &output
	// Do not retain or surface interpreter output: it can be provider-specific.
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return "", errPATPromptCanceled
		}
		return "", errors.New("unable to open PAT entry dialog")
	}

	pat := strings.TrimSuffix(output.String(), "\n")
	if pat == "" {
		return "", errors.New("PAT must not be empty")
	}
	return pat, nil
}
