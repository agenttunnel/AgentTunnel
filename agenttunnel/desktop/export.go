package main

import (
	"errors"
	"os"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// installExport answers the design export. The page proposes a file name; the
// user picks the path in the native save dialog, so a page never names where a
// file lands. The reply comes back as at:file-saved with the path, an empty path
// when cancelled, or an error.
func installExport(app *application.App) {
	app.Event.On("at:save-file", func(e *application.CustomEvent) {
		data, _ := e.Data.(map[string]any)
		name, _ := data["name"].(string)
		content, _ := data["content"].(string)
		go func() {
			path, dialogErr := app.Dialog.SaveFile().
				SetFilename(name).
				PromptForSingleSelection()
			path, err := saveChosen(path, dialogErr, content)
			reply := map[string]any{"path": path}
			if err != nil {
				reply = map[string]any{"path": "", "error": err.Error()}
			}
			app.Event.Emit("at:file-saved", reply)
		}()
	})
}

// errDialogCancelled is the error a save dialog returns when the user dismisses
// it on Windows. Wails keeps the sentinel in an internal package, so it is matched
// by its text. macOS and Linux return an empty path with no error instead.
var errDialogCancelled = errors.New("cancelled by user")

// saveChosen turns the save dialog's result into the reply: a dismissed dialog is
// a cancel (empty path, no error), any other dialog error is reported, and a
// chosen path is written.
func saveChosen(path string, dialogErr error, content string) (string, error) {
	if dialogErr != nil {
		if dialogErr.Error() == errDialogCancelled.Error() {
			return "", nil
		}
		return "", dialogErr
	}
	if err := writeExport(path, content); err != nil {
		return "", err
	}
	return path, nil
}

// writeExport writes an exported document to the path the user chose. An empty
// path means the dialog was cancelled, and nothing is written.
func writeExport(path, content string) error {
	if path == "" {
		return nil
	}
	return os.WriteFile(path, []byte(content), 0o644)
}
