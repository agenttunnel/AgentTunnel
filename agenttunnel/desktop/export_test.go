package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWriteExportWritesTheChosenPath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "design.md")
	if err := writeExport(path, "# Plan\n"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "# Plan\n" {
		t.Fatalf("file holds %q, want the exported text", got)
	}
}

func TestWriteExportCancelledWritesNothing(t *testing.T) {
	if err := writeExport("", "anything"); err != nil {
		t.Fatalf("cancelled export returned %v", err)
	}
}
