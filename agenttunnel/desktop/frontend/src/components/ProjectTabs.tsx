// The top tab strip: the environment's home pages on the left, the open
// projects beside them, then the projects picker. Extracted whole from App;
// which tab is lit lives in App's navigation state, this only draws it.

import type { HomePage, Project } from "../lib/appTypes";
import { ENV_PAGES } from "./EnvPages";
import { tabProps } from "../lib/tabProps";

export function ProjectTabs({
  homePage,
  projectId,
  fromAllThreads,
  workflowsOn,
  openProjects,
  runningByProject,
  pruneReadyCount,
  workflowWaiting,
  onHome,
  onOpenProject,
  onCloseProject,
  onShowProjects,
}: {
  homePage: HomePage;
  projectId: string | null;
  /** The strip dims when the All-threads view is showing. */
  fromAllThreads: boolean;
  /** Experimental pages (workflows) show only when the setting is on. */
  workflowsOn: boolean;
  /** Projects with an open tab, in tab order. */
  openProjects: Project[];
  /** Running agents per project id. */
  runningByProject: Record<string, number>;
  /** Worktrees ready to prune, for the badge on the Worktrees page. */
  pruneReadyCount: number;
  /** Workflow runs waiting for the user, for the badge on Workflows. */
  workflowWaiting: number;
  onHome: (page: HomePage) => void;
  onOpenProject: (id: string) => void;
  onCloseProject: (id: string) => void;
  onShowProjects: () => void;
}) {
  const homeTabOn = (page: HomePage) =>
    fromAllThreads ? page === "threads" : projectId === null && homePage === page;
  return (
    <div className="project-tabs">
      <div className="env-switch" role="tablist" aria-label="Environment">
        {ENV_PAGES.filter((pg) => !pg.experimental || workflowsOn).map((pg) => {
          const on = homeTabOn(pg.page);
          return (
            <div
              key={pg.page}
              className={`ptab pt-home${on ? " on" : ""}`}
              {...tabProps(on, () => onHome(pg.page))}
              title={pg.title}
              aria-label={pg.label}
            >
              <svg
                viewBox="0 0 24 24"
                width="13"
                height="13"
                fill="none"
                stroke="currentColor"
                strokeWidth="1.8"
                strokeLinecap="round"
                strokeLinejoin="round"
                aria-hidden="true"
              >
                {pg.icon}
              </svg>
              <span className="ptab-label">{pg.label}</span>
              {pg.page === "worktrees" && pruneReadyCount > 0 && (
                <span className="pt-count ok" title={`${pruneReadyCount} ready to prune`}>
                  {pruneReadyCount}
                </span>
              )}
              {pg.page === "workflows" && workflowWaiting > 0 && (
                <span className="pt-count" title={`${workflowWaiting} workflow run${workflowWaiting === 1 ? "" : "s"} waiting for you`}>
                  {workflowWaiting}
                </span>
              )}
            </div>
          );
        })}
      </div>
      <span className="pt-divider" aria-hidden="true" />
      <div className="pt-scroll" role="tablist" aria-label="Open projects">
        {openProjects.map((p) => {
          const busy = runningByProject[p.id] ?? 0;
          return (
            <div
              key={p.id}
              className={`ptab${p.id === projectId && !fromAllThreads ? " on" : ""}`}
              {...tabProps(p.id === projectId && !fromAllThreads, () => onOpenProject(p.id))}
              title={p.path || p.name}
            >
              <span className={`pt-led${busy > 0 ? " run" : ""}`} />
              <span className="pt-name">{p.name}</span>
              {busy > 0 && (
                <span className="pt-count" title={`${busy} running agent${busy === 1 ? "" : "s"}`}>
                  {busy}
                </span>
              )}
              <span
                className="pt-x"
                role="button"
                tabIndex={0}
                title={`Close ${p.name}`}
                aria-label={`Close ${p.name}`}
                onClick={(e) => {
                  e.stopPropagation();
                  onCloseProject(p.id);
                }}
                onKeyDown={(e) => {
                  if (e.key === "Enter" || e.key === " ") {
                    e.preventDefault();
                    e.stopPropagation();
                    onCloseProject(p.id);
                  }
                }}
              >
                ×
              </span>
            </div>
          );
        })}
      </div>
      <button className="pt-add" onClick={onShowProjects} title="Projects" aria-label="Projects">
        +
      </button>
    </div>
  );
}
