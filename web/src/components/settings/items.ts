import { label } from "./schema.ts";

// What the pages of a list's items say about each item, from its values.

const record = (value: unknown) => (value ?? {}) as Record<string, unknown>;

/** titleOf names an item by its label, else its key field; none while it has neither. */
export function titleOf(keyField: string, value: unknown): string | undefined {
  const item = record(value);
  for (const key of ["label", keyField]) {
    const v = item[key];
    if (typeof v === "string" && v) return v;
  }
  return undefined;
}

/** summaryOf is what an item's row says of it: the values of the fields
 * given that it has; a list as its words, a switch that is on by its name. */
export function summaryOf(fields: string[], value: unknown): string[] {
  const item = record(value);
  return fields.flatMap((key) => {
    const v = item[key];
    if (Array.isArray(v)) return v.length ? [v.join(", ")] : [];
    if (v === true) return [label(key)];
    return typeof v === "string" && v ? [v] : typeof v === "number" ? [String(v)] : [];
  });
}

/** andList joins names as "A, B and C". */
export function andList(names: string[]): string {
  if (names.length < 2) return names.join("");
  return `${names.slice(0, -1).join(", ")} and ${names.at(-1)}`;
}

/** covered is how many of the chats are also on the other list. */
export function covered(chats: string[], other: string[]): number {
  const on = new Set(other);
  return chats.filter((c) => on.has(c)).length;
}

/** indexOfKey is the place in a list of the item whose key field has the key, or -1. */
export function indexOfKey(items: unknown[], keyField: string, key: string): number {
  return items.findIndex((v) => record(v)[keyField] === key);
}

/** coverage says how many of the chats an item answers in, n of total, another module's list covers. */
export function coverage(n: number, total: number, one: string): string {
  return total === 0
    ? `This ${one} answers in no chats yet.`
    : `Covers ${n} of the ${total} chat${total === 1 ? "" : "s"} this ${one} answers in.`;
}
