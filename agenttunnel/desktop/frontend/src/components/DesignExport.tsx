import { useState } from "react";

export type DesignExportProps = {
  /** The design's source text: a plan's or a design's markdown. */
  text: string;
  threadTitle: string;
  onError: (message: string) => void;
};

/**
 * The Export group in a design header: the text as Markdown or as a self-contained
 * HTML page. Both plan and design threads use it. The export modules load on the
 * first click, so the board does not pay for them.
 */
export function DesignExport({ text, threadTitle, onError }: DesignExportProps) {
  const [exporting, setExporting] = useState(false);

  const exportAs = async (format: "md" | "html") => {
    setExporting(true);
    try {
      const { designFileName, designTitle, exportDesignHtml } = await import("../lib/designExport");
      const { saveTextFile } = await import("../lib/saveFile");
      const name = designFileName(text, threadTitle, format);
      if (format === "md") {
        await saveTextFile(name, text, "text/markdown");
      } else {
        await saveTextFile(name, await exportDesignHtml(text, designTitle(text, threadTitle)), "text/html");
      }
    } catch (e) {
      onError(e instanceof Error ? e.message : String(e));
    } finally {
      setExporting(false);
    }
  };

  return (
    <div className="design-export" role="group" aria-label="Export design">
      <span>Export</span>
      <button type="button" className="ghost sm" disabled={exporting} onClick={() => void exportAs("md")}>
        Markdown
      </button>
      <button type="button" className="ghost sm" disabled={exporting} onClick={() => void exportAs("html")}>
        HTML
      </button>
    </div>
  );
}
