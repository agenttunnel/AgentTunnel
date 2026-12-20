import React from "react";
import ReactDOM from "react-dom/client";
import "./style.css";
import "./styles/agents.css";
import "./styles/conversation.css";
import "./styles/navigation.css";
import "./styles/layout.css";
import "./styles/review.css";
import "./styles/pipeline.css";
import "./styles/workflows.css";
import "./styles/artifacts.css";
import "./styles/overlay.css";
import "./styles/home-art.css";
import "./styles/island.css";
import "./styles/pullrequests.css";
import "./styles/clusters.css";
import { inDesktopShell, installExternalLinks } from "./lib/rpc";

installExternalLinks();
// Shell-specific chrome (the macOS traffic-light inset) keys off this.
document.documentElement.dataset.shell = inDesktopShell() ? "desktop" : "web";

// The shell's launcher window loads the same page with ?overlay, and the
// status island's two windows with ?island (list=1 is the drop-down). Each
// view is its own chunk, so the launcher never parses the full app and vice
// versa.
const params = new URLSearchParams(window.location.search);
const overlay = params.has("overlay");
const island = params.has("island");
if (overlay) document.documentElement.dataset.view = "overlay";
if (island) document.documentElement.dataset.view = "island";
const root = ReactDOM.createRoot(document.getElementById("root") as HTMLElement);
(island ? import("./components/Island") : overlay ? import("./components/Overlay") : import("./App")).then(
  ({ default: View }) => {
    root.render(
      <React.StrictMode>
        <View />
      </React.StrictMode>,
    );
  },
);
