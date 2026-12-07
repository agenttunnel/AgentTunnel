package main

import (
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
			path, err := app.Dialog.SaveFile().
				SetFilename(name).
				PromptForSingleSelection()
			if err == nil {
				err = writeExport(path, content)
			}
			reply := map[string]any{"path": path}
			if err != nil {
				reply = map[string]any{"path": "", "error": err.Error()}
			}
			app.Event.Emit("at:file-saved", reply)
		}()
	})
}

// writeExport writes an exported document to the path the user chose. An empty
// path means the dialog was cancelled, and nothing is written.
func writeExport(path, content string) error {
	if path == "" {
		return nil
	}
	return os.WriteFile(path, []byte(content), 0o644)
}
