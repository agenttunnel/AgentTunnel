import { memo, useEffect, useRef, useState, type CSSProperties } from "react";
import { WORD, pickHomeArt, pixelCells, type HomeArtId } from "../lib/homeArt";

const CELLS = pixelCells();
const at = (i: number) => ({ "--i": i }) as CSSProperties;
/** The style shown last, kept across visits to Home. */
let last: HomeArtId | undefined;

/** The word as one span per letter, for the styles that move letters. */
function Letters({ style = at }: { style?: (i: number) => CSSProperties }) {
  return (
    <span className="art-word">
      {[...WORD].map((ch, i) => (
        <span key={i} className="art-letter" data-ch={ch} style={style(i)}>{ch}</span>
      ))}
    </span>
  );
}

/** Where each letter starts before Gather pulls the word together. */
const scatter = (i: number) =>
  ({ "--i": i, "--dx": `${((i * 73) % 11) * 22 - 110}px`, "--dy": `${((i * 47) % 7) * 24 - 72}px` }) as CSSProperties;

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
  if (id === "signal" || id === "flip" || id === "neon") return <Letters />;
  if (id === "gather") return <Letters style={scatter} />;
  if (id === "type") {
    return (
      <span className="art-typed">
        <Letters />
        <span className="art-cursor" style={at(WORD.length)} />
      </span>
    );
  }
  if (id === "glitch" || id === "extrude") {
    const layers = id === "glitch" ? [1, 2] : [5, 4, 3, 2, 1];
    return (
      <>
        {layers.map((i) => (
          <span key={i} className="art-word art-layer" style={at(i)}>{WORD}</span>
        ))}
        <span className="art-word art-front">{WORD}</span>
      </>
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
 * HomeArt is the wordmark at the top of the Home page. Each time it mounts it
 * shows a random style, and clicking it shows another. Loops animate transform
 * and opacity only and hold still while the window is in the background.
 */
export const HomeArt = memo(function HomeArt() {
  const [art, setArt] = useState(() => pickHomeArt(last));
  const root = useRef<HTMLDivElement>(null);

  useEffect(() => {
    last = art.id;
  }, [art]);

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
          key={art.id}
          className={`art-stage art-${art.id}`}
          title={`${art.label}. Click for another.`}
          aria-label="Show another wordmark style"
          onClick={() => setArt(pickHomeArt(art.id))}
        >
          <Art id={art.id} />
        </button>
      </h1>
    </div>
  );
});
