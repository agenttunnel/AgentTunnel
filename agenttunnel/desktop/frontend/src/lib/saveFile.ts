import { Events } from "@wailsio/runtime";
import { inDesktopShell } from "./rpc";

/**
 * Saves a text file and resolves to whether it was saved. In the desktop shell the
 * native save dialog picks the path (false when cancelled); in a browser the file
 * downloads. Rejects when the shell cannot write the file.
 */
export async function saveTextFile(name: string, content: string, mime: string): Promise<boolean> {
  if (!inDesktopShell()) {
    downloadText(name, content, mime);
    return true;
  }
  return new Promise((resolve, reject) => {
    let done = false;
    const off = Events.On("at:file-saved", (event: { data?: { path?: string; error?: string } }) => {
      if (done) return;
      done = true;
      if (typeof off === "function") off();
      if (event.data?.error) reject(new Error(event.data.error));
      else resolve(Boolean(event.data?.path));
    });
    try {
      Events.Emit("at:save-file", { name, content });
    } catch (e) {
      done = true;
      if (typeof off === "function") off();
      reject(e);
    }
  });
}

function downloadText(name: string, content: string, mime: string) {
  const url = URL.createObjectURL(new Blob([content], { type: `${mime};charset=utf-8` }));
  const a = document.createElement("a");
  a.href = url;
  a.download = name;
  document.body.appendChild(a);
  a.click();
  a.remove();
  window.setTimeout(() => URL.revokeObjectURL(url), 1000);
}
