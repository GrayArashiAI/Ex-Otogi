import { useQuery } from "@tanstack/react-query";
import { useSearch } from "@tanstack/react-router";
import { settingsQuery } from "@/queries/modules";
import { type JSONSchema, listTarget } from "./schema";

/** useListTarget gives, for a module, where a link to one of its allowlists
 * lands: on the item page being read when the list is claimed by a field of
 * its items. Until the settings arrive, links go to the module page. */
export function useListTarget(module: string) {
  const { data } = useQuery(settingsQuery({ module }));
  const search = useSearch({ strict: false }) as { in?: string; item?: string };
  const current = search.in && search.item ? { in: search.in, item: search.item } : undefined;
  return (list: string) =>
    data ? listTarget(data.schema as JSONSchema, data.settings, list, current) : { hash: `list-${list}` };
}
