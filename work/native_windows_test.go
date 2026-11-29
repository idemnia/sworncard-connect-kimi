//go:build windows

package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"runtime"
	"testing"
	"unsafe"
)

var procCredDeleteWForTest = advapi32.NewProc("CredDeleteW")

func TestPATCredentialStorageIsSeparatedRotatedAndDeleted(t *testing.T) {
	firstID := randomTestValue(t, "test-")
	secondID := randomTestValue(t, "test-")
	firstToken := randomTestValue(t, "synthetic-pat-")
	rotatedToken := randomTestValue(t, "synthetic-pat-")
	secondToken := randomTestValue(t, "synthetic-pat-")

	t.Cleanup(func() {
		if err := deletePATForTest(firstID); err != nil {
			t.Errorf("cleaning up first synthetic credential: %v", err)
		}
		if err := deletePATForTest(secondID); err != nil {
			t.Errorf("cleaning up second synthetic credential: %v", err)
		}
	})

	if _, err := readPAT(firstID); !errors.Is(err, errPATNotFound) {
		t.Fatalf("expected a fresh synthetic target to be absent, got %v", err)
	}
	if err := savePAT(firstID, firstToken); err != nil {
		t.Fatalf("saving first synthetic credential: %v", err)
	}
	if err := savePAT(secondID, secondToken); err != nil {
		t.Fatalf("saving second synthetic credential: %v", err)
	}

	assertPATEquals(t, firstID, firstToken, "first connection")
	assertPATEquals(t, secondID, secondToken, "second connection")

	if err := savePAT(firstID, rotatedToken); err != nil {
		t.Fatalf("rotating first synthetic credential: %v", err)
	}
	assertPATEquals(t, firstID, rotatedToken, "rotated first connection")
	assertPATEquals(t, secondID, secondToken, "unchanged second connection")

	if err := deletePATForTest(firstID); err != nil {
		t.Fatalf("deleting first synthetic credential: %v", err)
	}
	if _, err := readPAT(firstID); !errors.Is(err, errPATNotFound) {
		t.Fatalf("expected deleted synthetic target to be absent, got %v", err)
	}
	assertPATEquals(t, secondID, secondToken, "second connection after first deletion")
}

func TestCredentialTargetRejectsNamespaceEscapes(t *testing.T) {
	for _, id := range []string{"", "../other", "slash/value", "nul\x00value", "space value"} {
		if _, err := credentialTarget(id); err == nil {
			t.Fatal("expected invalid connection ID to be rejected")
		}
	}
}

func assertPATEquals(t *testing.T, id, expected, label string) {
	t.Helper()
	actual, err := readPAT(id)
	if err != nil {
		t.Fatalf("reading %s: %v", label, err)
	}
	if actual != expected {
		t.Fatalf("%s returned a different synthetic credential", label)
	}
}

func randomTestValue(t *testing.T, prefix string) string {
	t.Helper()
	bytes := make([]byte, 16)
	if _, err := rand.Read(bytes); err != nil {
		t.Fatalf("creating random synthetic test value: %v", err)
	}
	return prefix + hex.EncodeToString(bytes)
}

// deletePATForTest is compiled only into the test binary. Tests call it solely
// with random targets created under the dedicated Kimi Work namespace.
func deletePATForTest(id string) error {
	target, err := credentialTarget(id)
	if err != nil {
		return err
	}
	result, _, callErr := procCredDeleteWForTest.Call(
		uintptr(unsafe.Pointer(&target[0])),
		credTypeGeneric,
		0,
	)
	runtime.KeepAlive(target)
	if result == 0 {
		code := win32Code(callErr)
		if code == errorNotFound {
			return nil
		}
		return newWin32Error("test credential delete", code)
	}
	return nil
}
