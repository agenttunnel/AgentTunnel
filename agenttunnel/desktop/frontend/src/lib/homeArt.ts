/** The artistic renderings of the wordmark on the Home page. */
export const HOME_ARTS = [
  { id: "tunnel", label: "Tunnel" },
  { id: "signal", label: "Signal" },
  { id: "trace", label: "Trace" },
  { id: "pixel", label: "Pixel" },
  { id: "glitch", label: "Glitch" },
  { id: "flip", label: "Split-flap" },
  { id: "gather", label: "Gather" },
  { id: "neon", label: "Neon" },
  { id: "type", label: "Terminal" },
  { id: "extrude", label: "Extrude" },
] as const;

export type HomeArtId = (typeof HOME_ARTS)[number]["id"];

export const WORD = "agenttunnel";

/** A random style other than `previous`, so two loads in a row never match. */
export function pickHomeArt(previous?: HomeArtId, random: () => number = Math.random) {
  const choices = HOME_ARTS.filter((a) => a.id !== previous);
  return choices[Math.floor(random() * choices.length)];
}

// 5x5 block letters, only the ones the word needs.
const GLYPHS: Record<string, string[]> = {
  a: [".###.", "#...#", "#####", "#...#", "#...#"],
  g: [".####", "#....", "#..##", "#...#", ".###."],
  e: ["#####", "#....", "####.", "#....", "#####"],
  n: ["#...#", "##..#", "#.#.#", "#..##", "#...#"],
  t: ["#####", "..#..", "..#..", "..#..", "..#.."],
  u: ["#...#", "#...#", "#...#", "#...#", ".###."],
  l: ["#....", "#....", "#....", "#....", "#####"],
};

/** The lit cells of the word in block letters, one blank column between letters. */
export function pixelCells(word: string = WORD): { x: number; y: number }[] {
  return [...word].flatMap((ch, i) =>
    GLYPHS[ch].flatMap((row, y) =>
      [...row].flatMap((cell, x) => (cell === "#" ? [{ x: i * 6 + x, y }] : [])),
    ),
  );
}
