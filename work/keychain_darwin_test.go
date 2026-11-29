//go:build darwin

package main

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"testing"
)

func deletePATForTest(id string) error { return deletePAT(id) }

func TestKeychainRoundTripAndRotation(t *testing.T) {
	firstID := "test-" + syntheticValue(t)
	secondID := "test-" + syntheticValue(t)
	first := "scpat1.pc_" + syntheticValue(t) + "." + syntheticValue(t)
	rotated := "scpat1.pc_" + syntheticValue(t) + "." + syntheticValue(t)
	second := "scpat1.pc_" + syntheticValue(t) + "." + syntheticValue(t)

	t.Cleanup(func() {
		for _, id := range []string{firstID, secondID} {
			if err := deletePAT(id); err != nil && !errors.Is(err, errPATNotFound) {
				t.Errorf("delete synthetic credential: %v", err)
			}
		}
	})

	if _, err := readPAT(firstID); !errors.Is(err, errPATNotFound) {
		t.Fatal("fresh synthetic credential was unexpectedly present")
	}
	if err := savePAT(firstID, first); err != nil {
		t.Fatalf("save synthetic PAT: %v", err)
	}
	if err := savePAT(secondID, second); err != nil {
		t.Fatalf("save second synthetic PAT: %v", err)
	}
	got, err := readPAT(firstID)
	if err != nil || got != first {
		t.Fatal("first synthetic credential did not round-trip")
	}
	got, err = readPAT(secondID)
	if err != nil || got != second {
		t.Fatal("second synthetic credential did not round-trip")
	}
	if err := savePAT(firstID, rotated); err != nil {
		t.Fatalf("rotate synthetic PAT: %v", err)
	}
	got, err = readPAT(firstID)
	if err != nil || got != rotated {
		t.Fatal("rotated synthetic credential was not returned")
	}
	got, err = readPAT(secondID)
	if err != nil || got != second {
		t.Fatal("rotation altered a separate synthetic credential")
	}
}

func syntheticValue(t *testing.T) string {
	t.Helper()
	value := make([]byte, 32)
	if _, err := rand.Read(value); err != nil {
		t.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(value)
}
