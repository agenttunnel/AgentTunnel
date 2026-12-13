import { memo, useEffect, useRef, useState, type CSSProperties } from "react";
import { HOME_ARTS, HOME_ART_PREF, WORD, parseHomeArt, pixelCells, type HomeArtId } from "../lib/homeArt";
import { getPref, setPref } from "../lib/prefs";

const CELLS = pixelCells();
const at = (i: number) => ({ "--i": i }) as CSSProperties;

function Art({ id }: { id: HomeArtId }) {
  if (id === "tunnel") {
    return (
      <>
        {[0, 1, 2, 3].map((i) => (
          <span key={i} className="art-word art-echo" style={at(i)}>{WORD}</span>
        ))}
        <span className="art-word">{WORD}</span>
      </>
    );
  }
  if (id === "signal") {
    return (
      <span className="art-word">
        {[...WORD].map((ch, i) => (
          <span key={i} className="art-letter" data-ch={ch} style={at(i)}>{ch}</span>
        ))}
      </span>
    );
  }
  if (id === "trace") {
    return (
      <svg viewBox="0 0 600 120">
        <text x="300" y="86" textAnchor="middle" textLength="560" lengthAdjust="spacingAndGlyphs">{WORD}</text>
      </svg>
    );
  }
  return (
    <svg viewBox="-1 -1 67 7">
      {CELLS.map(({ x, y }) => (
        <rect key={`${x}.${y}`} x={x} y={y} width="0.82" height="0.82" rx="0.18" style={at(x)} />
      ))}
    </svg>
  );
}

/**
 * HomeArt is the wordmark at the top of the Home page, in a style the user
 * picks. Clicking it replays the animation. Tunnel and Signal loop on transform
 * and opacity only and hold still while the window is in the background; Trace
 * and Pixel play once.
 */
export const HomeArt = memo(function HomeArt() {
  const [art, setArt] = useState(() => parseHomeArt(getPref(HOME_ART_PREF)));
  const [run, setRun] = useState(0);
  const root = useRef<HTMLDivElement>(null);

  useEffect(() => {
    // Set on the element, so focus changes cost no React render.
    const sync = () => root.current?.toggleAttribute("data-paused", document.hidden || !document.hasFocus());
    sync();
    const events = ["focus", "blur"] as const;
    events.forEach((e) => window.addEventListener(e, sync));
    document.addEventListener("visibilitychange", sync);
    return () => {
      events.forEach((e) => window.removeEventListener(e, sync));
      document.removeEventListener("visibilitychange", sync);
    };
  }, []);

  return (
    <div className="home-art" ref={root}>
      <h1 aria-label={WORD}>
        <button
          type="button"
          key={`${art}.${run}`}
          className={`art-stage art-${art}`}
          title="Replay"
          aria-label={`Replay the ${WORD} animation`}
          onClick={() => setRun((n) => n + 1)}
        >
          <Art id={art} />
        </button>
      </h1>
      <div className="art-picker" role="group" aria-label="Wordmark style">
        {HOME_ARTS.map((a) => (
          <button
            type="button"
            key={a.id}
            aria-pressed={a.id === art}
            onClick={() => {
              setArt(a.id);
              setPref(HOME_ART_PREF, a.id);
            }}
          >
            {a.label}
          </button>
        ))}
      </div>
    </div>
  );
});
