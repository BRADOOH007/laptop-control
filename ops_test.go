package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestCleanTemp proves the cleaner removes old unlocked files and keeps
// recent ones, using a scratch TEMP instead of the real one.
func TestCleanTemp(t *testing.T) {
	scratch := t.TempDir()
	tempDir := filepath.Join(scratch, "Temp")
	sub := filepath.Join(tempDir, "some-app-cache")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(tempDir, "old.tmp")
	recent := filepath.Join(tempDir, "recent.tmp")
	nested := filepath.Join(sub, "nested.tmp")
	for _, p := range []string{old, recent, nested} {
		if err := os.WriteFile(p, []byte("0123456789"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-time.Hour)
	_ = os.Chtimes(old, past, past)
	_ = os.Chtimes(nested, past, past)

	t.Setenv("TEMP", tempDir)
	t.Setenv("LOCALAPPDATA", filepath.Join(scratch, "LocalAppData"))

	freed, removed, skipped, _ := cleanTemp()
	if removed < 2 {
		t.Fatalf("removed=%d skipped=%d freed=%.3f - expected the old files gone", removed, skipped, freed)
	}
	if _, err := os.Stat(recent); err != nil {
		t.Fatal("recent file must be kept")
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("old file should be removed")
	}
	if _, err := os.Stat(nested); !os.IsNotExist(err) {
		t.Fatal("nested old file should be removed")
	}
}
