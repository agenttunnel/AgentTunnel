import { afterEach, expect, test } from "bun:test";

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
});

// WebKit gives the desktop window's asset handler an empty body for a Blob, so
// the upload has to leave as bytes.
test("an image uploads as bytes, not as a Blob", async () => {
  let sent: unknown;
  globalThis.fetch = (async (_url: unknown, init?: RequestInit) => {
    sent = init?.body;
    return Response.json({ id: "a" });
  }) as typeof fetch;
  const { uploadImage } = await import("../src/lib/rpc");
  await uploadImage("", "tok", "th_x", new Blob([new Uint8Array([1, 2, 3])]), "a.png");
  expect(sent).toBeInstanceOf(ArrayBuffer);
  expect([...new Uint8Array(sent as ArrayBuffer)]).toEqual([1, 2, 3]);
});
