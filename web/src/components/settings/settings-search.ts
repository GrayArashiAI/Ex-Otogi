import { z } from "zod";

/** settingsSearch is what a settings page's address may carry: a person to
 * add to one of its lists naming people, as a chat's page sends them (see
 * people-lists); or the page of one item of a list (see itemOf), by its
 * list and key, or, while it is not saved, by its place in the list. */
export const settingsSearch = z.object({
  person: z.string().optional(),
  list: z.string().optional(),
  in: z.string().optional(),
  // A key such as 123 is read by the router as a number.
  item: z.coerce.string().optional(),
  new: z.number().int().min(0).optional().catch(undefined),
});

export type SettingsSearch = z.infer<typeof settingsSearch>;

/** itemAddress is the search of a saved item's page. */
export const itemAddress = (list: string, key: string): SettingsSearch => ({ in: list, item: key });

/** newItemAddress is the search of an unsaved item's page: its place in the list. */
export const newItemAddress = (list: string, index: number): SettingsSearch => ({ in: list, new: index });

/** Adding is a person to add to the list of settings whose field is list. */
export type Adding = { person: string; list: string };

/** addingOf is the person a settings page's address carries, if any. */
export const addingOf = (s: SettingsSearch): Adding | undefined =>
  s.person !== undefined || s.list !== undefined ? { person: s.person ?? "", list: s.list ?? "" } : undefined;
