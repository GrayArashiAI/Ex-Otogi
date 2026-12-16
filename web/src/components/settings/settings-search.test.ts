import assert from "node:assert/strict";
import { test } from "node:test";
import { itemOf } from "./schema.ts";
import { addingOf, itemAddress, newItemAddress, settingsSearch } from "./settings-search.ts";

test("an agent's address carries its list and key, an unsaved one its list and place", () => {
  const saved = settingsSearch.parse({ in: "profiles", item: "Eku" });
  assert.deepEqual(saved, { in: "profiles", item: "Eku" });
  assert.deepEqual(itemOf(saved), { list: "profiles", item: "Eku" });
  const unsaved = settingsSearch.parse({ in: "profiles", new: 3 });
  assert.deepEqual(itemOf(unsaved), { list: "profiles", index: 3 });
  assert.deepEqual(itemOf(settingsSearch.parse(itemAddress("profiles", "Eku"))), { list: "profiles", item: "Eku" });
  assert.deepEqual(itemOf(settingsSearch.parse(newItemAddress("profiles", 0))), { list: "profiles", index: 0 });
});

test("a key the router read as a number is still a key", () => {
  assert.deepEqual(itemOf(settingsSearch.parse({ in: "profiles", item: 123 })), { list: "profiles", item: "123" });
});

test("new is a place in the list, or nothing", () => {
  for (const bad of [-1, 1.5, "x", null]) {
    assert.equal(settingsSearch.parse({ in: "profiles", new: bad }).new, undefined);
    assert.equal(itemOf(settingsSearch.parse({ in: "profiles", new: bad })), undefined);
  }
  assert.equal(settingsSearch.parse({ in: "profiles", new: 0 }).new, 0);
});

test("an agent's address adds no person, and an address to add a person is no agent's", () => {
  assert.equal(addingOf(settingsSearch.parse({ in: "profiles", item: "Eku" })), undefined);
  assert.equal(addingOf(settingsSearch.parse({ in: "profiles", new: 2 })), undefined);
  assert.equal(addingOf(settingsSearch.parse({})), undefined);
  const adding = settingsSearch.parse({ person: "telegram:user:1", list: "people" });
  assert.deepEqual(addingOf(adding), { person: "telegram:user:1", list: "people" });
  assert.equal(itemOf(adding), undefined);
});
