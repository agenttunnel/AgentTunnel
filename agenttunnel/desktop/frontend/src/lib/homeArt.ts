/** The artistic renderings of the wordmark on the Home page. */
export const HOME_ARTS = [
  { id: "tunnel", label: "Tunnel" },
  { id: "signal", label: "Signal" },
  { id: "trace", label: "Trace" },
  { id: "pixel", label: "Pixel" },
] as const;

export type HomeArtId = (typeof HOME_ARTS)[number]["id"];

export const WORD = "agenttunnel";
export const HOME_ART_PREF = "agenttunnel.homeArt";

/** A saved choice, falling back to the first style when unset or unknown. */
export function parseHomeArt(saved: string | null): HomeArtId {
  return HOME_ARTS.find((a) => a.id === saved)?.id ?? HOME_ARTS[0].id;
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
