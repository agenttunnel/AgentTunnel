// What a window says about its link to a daemon on another machine.
import { expect, test } from "bun:test";
import { linkDownText, linkRow, type LinkState } from "../src/lib/remoteLink";

const link = (state?: LinkState) => ({ paired: true, name: "office-pi", state });

test("only a live link reads as connected", () => {
  expect(linkRow(link("live"))).toEqual({ label: "office-pi", state: "connected", text: "Connected" });
  for (const s of ["attaching", "offline", "reconnecting", "revoked", undefined] as const) {
    expect(linkRow(link(s)).state).not.toBe("connected");
  }
  expect(linkRow(link("revoked")).state).toBe("error");
});

test("the banner names what is down", () => {
  expect(linkDownText(null)).toContain("Reconnecting to the daemon");
  expect(linkDownText({ paired: false })).toContain("Reconnecting to the daemon");
  expect(linkDownText(link("offline"))).toContain("office-pi is not connected to the relay");
  expect(linkDownText(link("reconnecting"))).toContain("Reconnecting to office-pi");
  expect(linkDownText(link("revoked"))).toContain("Pair it again");
});
