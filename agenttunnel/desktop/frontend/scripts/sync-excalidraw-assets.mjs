// Copies Excalidraw's font files into public/excalidraw-assets, which Vite
// serves in dev and copies into dist. Excalidraw fetches fonts relative to
// window.EXCALIDRAW_ASSET_PATH and falls back to esm.sh when a file is missing,
// so the desktop app needs the files locally to work offline. Locales are not
// copied: Vite bundles them as lazy chunks. The output is generated and ignored.
import { cp, mkdir, rm, access } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const from = path.join(root, "node_modules/@excalidraw/excalidraw/dist/prod/fonts");
const outDir = path.join(root, "public/excalidraw-assets");

// Fails loudly when the package is not installed, rather than shipping a canvas with no fonts.
await access(from);
await rm(outDir, { recursive: true, force: true });
await mkdir(outDir, { recursive: true });
await cp(from, path.join(outDir, "fonts"), { recursive: true });
console.log(`excalidraw fonts -> ${path.relative(root, path.join(outDir, "fonts"))}`);
