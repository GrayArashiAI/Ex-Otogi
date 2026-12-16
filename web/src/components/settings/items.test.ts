import assert from "node:assert/strict";
import { test } from "node:test";
import { andList, covered, indexOfKey, summaryOf, titleOf } from "./items.ts";

test("an item is titled by its label, else its key", () => {
  assert.equal(titleOf("name", { name: "Eku", label: "艾可" }), "艾可");
  assert.equal(titleOf("name", { name: "Luna", label: "" }), "Luna");
  assert.equal(titleOf("name", { name: "" }), undefined);
  assert.equal(titleOf("name", undefined), undefined);
});

test("a summary says the values the item has, in the order given", () => {
  const value = { provider: "gemini", model: "flash", keywords: ["eku", "艾可"], mention: true, extra: "x" };
  assert.deepEqual(summaryOf(["provider", "model", "keywords", "mention"], value), [
    "gemini",
    "flash",
    "eku, 艾可",
    "Mention",
  ]);
  assert.deepEqual(summaryOf(["provider", "keywords", "mention", "model"], { keywords: [], mention: false }), []);
});

test("names are joined in words", () => {
  assert.equal(andList([]), "");
  assert.equal(andList(["Luna"]), "Luna");
  assert.equal(andList(["Luna", "Mizuki"]), "Luna and Mizuki");
  assert.equal(andList(["A", "B", "C"]), "A, B and C");
});

test("covered counts the chats that are on both lists", () => {
  assert.equal(covered(["a", "b", "c"], ["b", "c", "d"]), 2);
  assert.equal(covered([], ["a"]), 0);
});

test("a saved item is found by its key", () => {
  const items = [{ name: "Eku" }, { name: "Luna" }, null];
  assert.equal(indexOfKey(items, "name", "Luna"), 1);
  assert.equal(indexOfKey(items, "name", "Nobody"), -1);
});
