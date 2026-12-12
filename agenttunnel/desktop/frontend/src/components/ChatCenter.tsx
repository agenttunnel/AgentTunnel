// The chat center of an open thread: the streamed transcript with its
// banners, setup wizard, question cards and working log, plus the composer
// beneath. Extracted whole from App so the conversation surface lives in one
// file; the values it reads stay in App and arrive as props. The wizard and
// the composer keep their own props objects, forwarded as they were built.

import type { RefObject, UIEvent } from "react";
import type { Agent, ThreadState, ThreadSummary } from "../lib/appTypes";
import type { ReplySource } from "../lib/liveLog";
import type { Message, MessageActions, MessageImageConn } from "./Transcript";
import { MessageActionsContext, MessageImageContext, TurnBlock } from "./Transcript";
import type { ThreadWizardProps } from "./ThreadWizard";
import type { RunMode } from "./ThreadSetup";
import type { ComposerProps } from "./Composer";
import { Composer } from "./Composer";
import { EmptyChat } from "./EmptyChat";
import { QuestionCard } from "./QuestionCard";
import { ThreadWizard } from "./ThreadWizard";
import { TurnLog } from "./TurnActivity";
import { NextStep } from "./NextStep";

export function ChatCenter({
  // The stream's scroll state stays in App: followStream reads it.
  streamRef,
  onStreamScroll,
  atTop,
  atBottom,
  scrollTop,
  scrollBottom,
  streamClass,
  // Banners above the transcript.
  activeSummary,
  threads,
  onUnschedule,
  onError,
  selectThread,
  // The thread being shown.
  activeId,
  thread,
  error,
  setupMode,
  wizard,
  wizardKey,
  // Empty-chat framing around the composer.
  chatEmpty,
  runMode,
  setupSummary,
  changeSetup,
  pickStarter,
  // The transcript.
  turnBlocks,
  messageIndex,
  messageTotal,
  reply,
  followStream,
  running,
  busy,
  turnOutcome,
  checkpointByAnchor,
  rewindLocked,
  turnIdle,
  rewoundAt,
  messageActions,
  messageImages,
  agentLabel,
  answerQuestion,
  dismissQuestion,
  afterQuestion,
  // Around the transcript.
  showNextStep,
  hasWorktreePR,
  onNextFiles,
  onNextPR,
  logOpen,
  shellThread,
  stopTurn,
  rewindingHere,
  rewindNote,
  olderRemaining,
  olderBusy,
  onLoadOlder,
  composer,
}: {
  streamRef: RefObject<HTMLDivElement | null>;
  /** Reports the stream's scroll: pinned-to-bottom and past-the-top pills. */
  onStreamScroll: (e: UIEvent<HTMLDivElement>) => void;
  atTop: boolean;
  atBottom: boolean;
  scrollTop: () => void;
  scrollBottom: () => void;
  /** Extra classes for the stream container. */
  streamClass: string;
  activeSummary: ThreadSummary | null;
  threads: ThreadSummary[];
  onUnschedule: () => Promise<void>;
  onError: (message: string | null, threadId?: string | null) => void;
  selectThread: (id: string | null) => void;
  activeId: string | null;
  thread: ThreadState | null;
  error: string | null;
  setupMode: boolean;
  /** The wizard inside the setup view, with App still building its props. */
  wizard: ThreadWizardProps;
  /** The wizard's key: the thread being set up. */
  wizardKey: string | null;
  chatEmpty: boolean;
  runMode: (t: ThreadState) => RunMode;
  setupSummary: (t: ThreadState | null) => string;
  changeSetup: () => void;
  pickStarter: (text: string) => void;
  turnBlocks: Message[][];
  messageIndex: Map<string, number>;
  messageTotal: number;
  reply: ReplySource | null;
  followStream: () => void;
  running: Agent[];
  busy: boolean;
  turnOutcome: string | undefined;
  checkpointByAnchor: Map<string, string>;
  rewindLocked: boolean;
  turnIdle: boolean;
  rewoundAt: string | undefined;
  messageActions: MessageActions;
  messageImages: MessageImageConn | null;
  agentLabel: (agentId: string) => string;
  answerQuestion: (questionId: string, selected: string[], text: string) => Promise<void>;
  dismissQuestion: (questionId: string) => Promise<void>;
  afterQuestion: () => void;
  showNextStep: boolean;
  hasWorktreePR: boolean;
  onNextFiles: () => void;
  onNextPR: () => void;
  logOpen: boolean;
  shellThread: string | null;
  stopTurn: () => void;
  rewindingHere: boolean;
  rewindNote: { threadId: string; text: string } | null;
  /** Messages older than the loaded window, fetchable from the stream's top. */
  olderRemaining: number;
  olderBusy: boolean;
  onLoadOlder: () => void;
  composer: ComposerProps;
}) {
  return (
    <>
      <div className={`stream${chatEmpty ? " is-empty" : ""}${streamClass ? ` ${streamClass}` : ""}`} ref={streamRef as RefObject<HTMLDivElement>} onScroll={onStreamScroll}>
        {/* Zero-height sticky anchor: mounting the jump-to-top pill
            never shifts the transcript (it overlays, unlike a plain
            sticky sibling, which would push content down). */}
        <div className="scroll-top-anchor">
          {olderRemaining > 0 && (
            <button
              type="button"
              className="scroll-top"
              disabled={olderBusy}
              onClick={onLoadOlder}
              aria-label={`Load ${olderRemaining} older messages`}
              title="Older turns load on demand"
            >
              {olderBusy ? "Loading…" : `Load ${olderRemaining} older`}
            </button>
          )}
          {atTop && !setupMode && (
            <button
              type="button"
              className="scroll-top"
              onClick={scrollTop}
              aria-label="Jump to top of thread"
              title="Jump to top of thread"
            >
              ↑
            </button>
          )}
        </div>
        {activeSummary?.waiting && (
          <div className="schedule-banner">
            <div className="schedule-banner-main">
              <div className="schedule-banner-title">
                <span className="pill wait">◷ Scheduled</span>
                <span className="schedule-waiting">
                  waiting on{" "}
                  {activeSummary.waiting.dependsOn
                    .map((id) => threads.find((t) => t.id === id)?.title ?? id)
                    .join(", ")}
                </span>
              </div>
              <div className="schedule-prompt" title={activeSummary.waiting.prompt}>
                {activeSummary.waiting.prompt}
              </div>
            </div>
            <button
              type="button"
              className="schedule-cancel"
              onClick={() => {
                onUnschedule().catch((e) =>
                  onError(e instanceof Error ? e.message : String(e)),
                );
              }}
            >
              Cancel
            </button>
          </div>
        )}
        {activeSummary?.controlledBy && (
          <button
            type="button"
            className="controlled-link"
            title="Open the thread that relaunched this one"
            onClick={() => {
              if (activeSummary.controlledBy) selectThread(activeSummary.controlledBy);
            }}
          >
            ⌁ Controlled by{" "}
            {threads.find((t) => t.id === activeSummary.controlledBy)?.title ??
              activeSummary.controlledBy}
          </button>
        )}
        {setupMode && thread && (
          <div className="setup-view">
            <ThreadWizard key={wizardKey ?? undefined} {...wizard} />
          </div>
        )}
        {activeId && !thread && !error && <div className="empty-state">Loading thread…</div>}
        {chatEmpty && thread && (
          <EmptyChat
            part="intro"
            mode={thread.interview ? "interview" : runMode(thread)}
            summary={setupSummary(thread)}
            onChangeSetup={changeSetup}
            onStarter={pickStarter}
          />
        )}
        <MessageActionsContext.Provider value={messageActions}>
          <MessageImageContext.Provider value={messageImages}>
            {turnBlocks.map((turn, i) => (
              <TurnBlock
                key={turn[0].id}
                turn={turn}
                index={messageIndex}
                total={messageTotal}
                streaming={i === turnBlocks.length - 1 ? reply : null}
                onStreamGrow={followStream}
                changes={i === turnBlocks.length - 1 && running.length === 0 && !busy}
                outcome={i === turnBlocks.length - 1 ? turnOutcome : undefined}
                checkpointId={checkpointByAnchor.get(turn[0].id)}
                rewindLocked={checkpointByAnchor.has(turn[0].id) && rewindLocked}
                changesLocked={i === turnBlocks.length - 1 && !turnIdle}
                rewoundAt={i === turnBlocks.length - 1 ? rewoundAt : undefined}
                foldable={i < turnBlocks.length - 1}
              />
            ))}
          </MessageImageContext.Provider>
        </MessageActionsContext.Provider>
        {(thread?.questions ?? []).map(
          (q) =>
            q.status !== "pending" && (
              <QuestionCard
                key={q.questionId}
                question={q}
                askedBy={agentLabel(q.agentId)}
                onAnswer={(selected, text) => answerQuestion(q.questionId, selected, text)}
                onDismiss={() => dismissQuestion(q.questionId)}
              />
            ),
        )}
        {showNextStep && (
          <NextStep hasPR={hasWorktreePR} onFiles={onNextFiles} onPR={onNextPR} />
        )}
        {running.length > 0 && logOpen && (
          <TurnLog
            onLines={followStream}
            agents={thread?.agents ?? undefined}
            reply={reply}
            threadId={activeId}
          />
        )}
        {/* Open questions sit last, next to the composer, so the working
            log can never push them out of view. */}
        {(thread?.questions ?? []).map(
          (q) =>
            q.status === "pending" && (
              <QuestionCard
                key={q.questionId}
                question={q}
                askedBy={agentLabel(q.agentId)}
                onAnswer={(selected, text) => answerQuestion(q.questionId, selected, text)}
                onDismiss={() => dismissQuestion(q.questionId)}
                onSettled={afterQuestion}
              />
            ),
        )}
        {shellThread === activeId && shellThread !== null && (
          <div className="activity">
            <div className="act-head">
              <span className="act-led" />
              <span className="act-label">Running shell command</span>
              <button className="stop-btn" onClick={stopTurn} title="Stop this command">
                Stop
              </button>
            </div>
          </div>
        )}
        {error && <div className="empty-state err-text">Something went wrong: {error}</div>}
        {rewindingHere && (
          <div className="empty-state hint" role="status">
            Rewinding…
          </div>
        )}
        {rewindNote?.threadId === activeId && (
          <div className="empty-state hint" role="status">
            {rewindNote.text}
          </div>
        )}
        {!atBottom && !setupMode && (
          <button
            type="button"
            className="scroll-bottom"
            onClick={scrollBottom}
            aria-label="Scroll to latest message"
            title="Scroll to latest"
          >
            ↓
          </button>
        )}
      </div>

      <Composer {...composer} />
      {chatEmpty && thread && (
        <EmptyChat
          part="rest"
          mode={thread.interview ? "interview" : runMode(thread)}
          summary={setupSummary(thread)}
          onChangeSetup={changeSetup}
          onStarter={pickStarter}
        />
      )}
    </>
  );
}
