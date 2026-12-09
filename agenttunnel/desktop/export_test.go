package main

import (
	"errors"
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

func TestSaveChosenDismissedDialogIsACancel(t *testing.T) {
	path, err := saveChosen("", errDialogCancelled, "anything")
	if err != nil {
		t.Fatalf("dismissed dialog returned %v, want a cancel", err)
	}
	if path != "" {
		t.Fatalf("dismissed dialog returned path %q, want empty", path)
	}
}

func TestSaveChosenDialogFailureIsReported(t *testing.T) {
	_, err := saveChosen("", errors.New("dialog unavailable"), "anything")
	if err == nil || err.Error() != "dialog unavailable" {
		t.Fatalf("dialog failure returned %v, want it reported", err)
	}
}

func TestSaveChosenWritesTheChosenPath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plan.html")
	got, err := saveChosen(path, nil, "<!doctype html>")
	if err != nil {
		t.Fatal(err)
	}
	if got != path {
		t.Fatalf("saved to %q, want %q", got, path)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "<!doctype html>" {
		t.Fatalf("file holds %q (err %v), want the exported text", data, err)
	}
}
