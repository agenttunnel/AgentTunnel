import type { ReactNode } from "react";
import type { HomePage } from "../lib/appTypes";
import { ALT } from "../lib/navKeys";

/** Environment-level pages, left of the open projects in the tab strip. */
export const ENV_PAGES: { page: HomePage; label: string; title: string; icon: ReactNode; experimental?: boolean }[] = [
  {
    page: "home",
    label: "Home",
    title: "What needs you, what is running, and where to pick up",
    icon: (
      <>
        <path d="M3 10.5 12 3l9 7.5" />
        <path d="M5 9.5V21h14V9.5" />
        <path d="M10 21v-6h4v6" />
      </>
    ),
  },
  {
    page: "projects",
    label: "Projects",
    title: "All projects",
    icon: (
      <>
        <rect x="3" y="3" width="7" height="7" rx="1.5" />
        <rect x="14" y="3" width="7" height="7" rx="1.5" />
        <rect x="3" y="14" width="7" height="7" rx="1.5" />
        <rect x="14" y="14" width="7" height="7" rx="1.5" />
      </>
    ),
  },
  {
    page: "threads",
    label: "Threads",
    title: `Every project's threads in one list (${ALT}Tab)`,
    icon: <path d="M8 6h13M8 12h13M8 18h13M3 6h.01M3 12h.01M3 18h.01" />,
  },
  {
    page: "inherited",
    label: "Inherited",
    title: "Context every agent inherits, and suggested harness improvements",
    icon: (
      <>
        <path d="M4 19.5A2.5 2.5 0 0 1 6.5 17H20" />
        <path d="M6.5 2H20v20H6.5A2.5 2.5 0 0 1 4 19.5v-15A2.5 2.5 0 0 1 6.5 2z" />
      </>
    ),
  },
  {
    page: "orchestrator",
    label: "Orchestrator",
    title: "Master orchestrator: work across projects",
    icon: <path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z" />,
  },
  {
    page: "worktrees",
    label: "Worktrees",
    title: "Every project's worktrees",
    icon: (
      <>
        <line x1="6" y1="3" x2="6" y2="15" />
        <circle cx="18" cy="6" r="3" />
        <circle cx="6" cy="18" r="3" />
        <path d="M18 9a9 9 0 0 1-9 9" />
      </>
    ),
  },
  {
    page: "clusters",
    label: "Clusters",
    title: "Kubernetes clusters via Teleport, with AI threads to investigate them",
    icon: (
      <>
        <path d="M12 3 4 7.5v9L12 21l8-4.5v-9L12 3z" />
        <path d="M12 12 4 7.5M12 12l8-4.5M12 12v9" />
        <circle cx="12" cy="12" r="1.2" />
      </>
    ),
  },
  {
    page: "pulls",
    label: "Pull requests",
    title: "Every project's pull and merge requests",
    icon: (
      <>
        <circle cx="6" cy="6" r="2.5" />
        <circle cx="6" cy="18" r="2.5" />
        <circle cx="18" cy="18" r="2.5" />
        <path d="M6 8.5v7M18 15.5V9a3 3 0 0 0-3-3h-3m2.5-2.5L12 6l2.5 2.5" />
      </>
    ),
  },
  {
    page: "deliverables",
    label: "Deliverables",
    title: "Each thread's turn output as markdown, with a link back to the thread",
    icon: (
      <>
        <path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z" />
        <path d="M14 2v6h6M8 13h8M8 17h5" />
      </>
    ),
  },
  {
    page: "stats",
    label: "Stats",
    title: "Harness stats across all projects",
    icon: <path d="M4 20V10M10 20V4M16 20v-7M22 20H2" />,
  },
  {
    page: "workflows",
    label: "Workflows",
    title: "Experimental: draw a workflow once and run it on any task",
    experimental: true,
    icon: (
      <>
        <rect x="3" y="3" width="6" height="5" rx="1" />
        <rect x="15" y="16" width="6" height="5" rx="1" />
        <rect x="15" y="3" width="6" height="5" rx="1" />
        <path d="M9 5.5h6M18 8v8M9 5.5 15 18.5" />
      </>
    ),
  },
  {
    page: "knowledge",
    label: "Knowledge",
    title: "Knowledge graph: what every project's threads found",
    icon: (
      <>
        <circle cx="6" cy="6" r="2.5" />
        <circle cx="18" cy="8" r="2.5" />
        <circle cx="10" cy="18" r="2.5" />
        <path d="M8.3 7l7.4 1M7 8.3l2.2 7.4M16.5 10l-4.8 6" />
      </>
    ),
  },
];
