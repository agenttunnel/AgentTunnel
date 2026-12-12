import React from "react";
import ReactDOM from "react-dom/client";
import "./style.css";
import "./styles/threads-list.css";
import "./styles/chat.css";
import "./styles/ui.css";
import "./styles/panels.css";
import "./styles/context.css";
import "./styles/files.css";
import "./styles/markdown.css";
import "./styles/projects.css";
import "./styles/sheets.css";
import "./styles/harness.css";
import "./styles/menus.css";
import "./styles/questions.css";
import "./styles/graph.css";
import "./styles/playback.css";
import "./styles/pr.css";
import "./styles/dialogs.css";
import "./styles/master.css";
import "./styles/agents.css";
import "./styles/conversation.css";
import "./styles/navigation.css";
import "./styles/layout.css";
import "./styles/review.css";
import "./styles/pipeline.css";
import "./styles/workflows.css";
import "./styles/overlay.css";
import { inDesktopShell, installExternalLinks } from "./lib/rpc";

installExternalLinks();
// Shell-specific chrome (the macOS traffic-light inset) keys off this.
document.documentElement.dataset.shell = inDesktopShell() ? "desktop" : "web";

// The shell's launcher window loads the same page with ?overlay. Each view is
// its own chunk, so the launcher never parses the full app and vice versa.
const overlay = new URLSearchParams(window.location.search).has("overlay");
if (overlay) document.documentElement.dataset.view = "overlay";
const root = ReactDOM.createRoot(document.getElementById("root") as HTMLElement);
(overlay ? import("./components/Overlay") : import("./App")).then(({ default: View }) => {
  root.render(
    <React.StrictMode>
      <View />
    </React.StrictMode>,
  );
});
