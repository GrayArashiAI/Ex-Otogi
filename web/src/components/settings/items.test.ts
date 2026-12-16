import assert from "node:assert/strict";
import { test } from "node:test";
import { andList, coverage, covered, indexOfKey, summaryOf, titleOf } from "./items.ts";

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

test("coverage says how much of where an item answers a list covers", () => {
  assert.equal(coverage(0, 0, "agent"), "This agent answers in no chats yet.");
  assert.equal(coverage(0, 1, "agent"), "Covers 0 of the 1 chat this agent answers in.");
  assert.equal(coverage(1, 1, "agent"), "Covers 1 of the 1 chat this agent answers in.");
  assert.equal(coverage(2, 3, "agent"), "Covers 2 of the 3 chats this agent answers in.");
});
