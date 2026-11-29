package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Work installs its own copy of the client. Test that the OS allows that copy
// to use a credential saved by the setup process. Both executables here are
// test binaries. No token input mode exists in the distributed client.
func TestVaultAcrossWorkCopy(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	copyPath := filepath.Join(t.TempDir(), programName())
	if err := os.WriteFile(copyPath, content, 0700); err != nil {
		t.Fatal(err)
	}
	id := "test-" + randomPart(t)
	token := randomPart(t)
	if err := savePAT(id, token); err != nil {
		t.Fatal("cannot save test credential")
	}
	t.Cleanup(func() {
		if err := deletePATForTest(id); err != nil {
			t.Fatal("cannot clean up test credential")
		}
	})
	input, err := json.Marshal([]string{id, token})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, copyPath, "-test.run=^TestCopiedVaultReader$")
	cmd.Env = append(os.Environ(), "SWORNCARD_TEST_COPIED_READER=1")
	cmd.Stdin = bytes.NewReader(input)
	if err = cmd.Run(); err != nil {
		t.Fatal("the copied test executable could not read the synthetic credential")
	}
}

func TestCopiedVaultReader(t *testing.T) {
	if os.Getenv("SWORNCARD_TEST_COPIED_READER") != "1" {
		return
	}
	var input []string
	if err := json.NewDecoder(os.Stdin).Decode(&input); err != nil || len(input) != 2 || len(input[0]) < 5 || input[0][:5] != "test-" {
		t.Fatal("invalid synthetic input")
	}
	saved, err := readPAT(input[0])
	if err != nil || saved != input[1] {
		t.Fatal("synthetic credential unavailable")
	}
}
