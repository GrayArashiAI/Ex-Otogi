// A module whose settings hold a list with x-summary, such as chat's agents,
// shows the list as a card of rows and each item as a page of its own. The
// pages are the body of the one settings card, so the pages share its form,
// its save bar, and its leave confirmation.

import { getBy, useStore } from "@tanstack/react-form";
import { useQuery, useSuspenseQuery } from "@tanstack/react-query";
import { Link, useLocation } from "@tanstack/react-router";
import { ArrowDown, ArrowUp, ChevronRight, Plus, Trash2 } from "lucide-react";
import { type ReactNode, useEffect, useEffectEvent, useMemo, useState } from "react";
import type { Schemas } from "@/api/client";
import { AllowlistCard, AllowlistChats } from "@/components/allowlist-card";
import { Card, CardHeader, CardInset, rows } from "@/components/card";
import { Notice } from "@/components/notice";
import { StatusDot } from "@/components/status-dot";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { listMeta, moduleMeta, moduleState } from "@/lib/meta";
import { cn, textLink } from "@/lib/utils";
import { allowlistQuery, modulesQuery } from "@/queries/modules";
import { andList, coverage, covered, indexOfKey, summaryOf, titleOf } from "./items";
import {
  badges,
  blank,
  claimed,
  groupSlug,
  groupsOf,
  type itemOf,
  type JSONSchema,
  label,
  moduleKeys,
  noun,
  properties,
  resolve,
  shared,
  summaryList,
} from "./schema";
import {
  cardClass,
  FieldList,
  GroupCard,
  GroupNav,
  InGroups,
  Row,
  RowProblems,
  SectionNav,
  useSettings,
} from "./schema-form";
import { itemAddress, newItemAddress, type SettingsSearch } from "./settings-search";

type Module = Schemas["Module"];
type Selection = ReturnType<typeof itemOf>;

/** Go changes the address of the page, in place of leaving it when replace. */
export type Go = (search: SettingsSearch, options?: { replace?: boolean }) => void;

const record = (value: unknown) => (value ?? {}) as Record<string, unknown>;

/** useAgents reads the list of the settings that has pages, and the item an address picks. */
function useAgents(sel: Selection) {
  const { root, form, added } = useSettings();
  const list = summaryList(root, root);
  const prop = list ? properties(root).find(([k]) => k === list)?.[1] : undefined;
  const listSchema = prop && resolve(root, prop);
  const item = resolve(root, listSchema?.items ?? {});
  const keyField = listSchema?.["x-key"] ?? "name";
  const values = useStore(form.store, (s) => ((list && getBy(s.values, list)) as unknown[] | undefined) ?? []);
  const at =
    !sel || sel.list !== list
      ? -1
      : sel.item !== undefined
        ? indexOfKey(values, keyField, sel.item)
        : (sel.index ?? -1);
  const index = at < values.length ? at : -1;
  const value = index >= 0 ? record(values[index]) : undefined;
  const path = `${list}[${index}]`;
  return {
    list: list ?? "",
    listSchema: listSchema ?? {},
    item,
    keyField,
    values,
    index,
    value,
    path,
    key: typeof value?.[keyField] === "string" ? (value[keyField] as string) : "",
    /** unsaved is whether the item was added since the form last started over from a revision. */
    unsaved: added.has(path),
    one: noun(label(list ?? "")),
  };
}

/** useHashScroll goes to the element an address's hash names once the page has it. */
function useHashScroll(page: string) {
  const hash = useLocation({ select: (l) => l.hash });
  // biome-ignore lint/correctness/useExhaustiveDependencies: another page is another set of elements
  useEffect(() => {
    if (hash) document.getElementById(hash.replace(/^#/, ""))?.scrollIntoView();
  }, [hash, page]);
}

/** ItemTop is the heading of an item's page: where it is in the module, its title, and what it is. */
export function ItemTop({ module, sel }: { module: string; sel: Selection }) {
  const a = useAgents(sel);
  const title = a.value ? (titleOf(a.keyField, a.value) ?? `New ${a.one}`) : (sel?.item ?? `New ${a.one}`);
  const about = a.value
    ? [a.value.label && a.key, ...summaryOf(a.listSchema["x-summary"] ?? [], a.value)].filter(Boolean)
    : [];
  return (
    <div className="mb-6">
      <nav aria-label="Breadcrumb" className="text-muted-foreground text-sm">
        <Link
          to="/modules/$module"
          params={{ module }}
          search={{}}
          className="rounded-sm outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring"
        >
          {moduleMeta(module).title}
        </Link>
        {" / "}
        <span className="text-foreground">{title}</span>
      </nav>
      <h1 className="font-bold text-2xl leading-tight tracking-[-0.035em] sm:text-[1.875rem]">{title}</h1>
      {about.length > 0 && <p className="font-mono text-muted-foreground text-sm">{about.join(" · ")}</p>}
    </div>
  );
}

/** PagedBody is the settings card's body: the list of items, or the page of one. */
export function PagedBody({
  module,
  sel,
  go,
  activity,
}: {
  module: Module;
  sel: Selection;
  go: Go;
  /** activity ends the module's page, under its own anchor. */
  activity: ReactNode;
}) {
  const a = useAgents(sel);
  const { added } = useSettings();
  useHashScroll(sel ? `${sel.list}/${sel.item ?? sel.index}` : "");
  // An unsaved item that is gone, as when its edits are discarded, leaves
  // its page for the list; once it is saved it has an address by its key.
  const settle = useEffectEvent(() => {
    if (!sel || sel.index === undefined) return;
    if (!a.value) go({}, { replace: true });
    else if (!added.has(a.path) && a.key) go(itemAddress(a.list, a.key), { replace: true });
  });
  // biome-ignore lint/correctness/useExhaustiveDependencies: settle reads the item as it is, and runs when the item changes
  useEffect(() => {
    settle();
  }, [a.value, a.key, a.unsaved]);
  if (!sel) return <ListPage module={module} go={go} activity={activity} />;
  if (!a.value) {
    if (sel.index !== undefined) return null;
    return (
      <Notice title={`No ${a.one} called ${sel.item}`}>
        <p className="mt-0.5">
          It may have been removed.{" "}
          <Link to="/modules/$module" params={{ module: module.id }} search={{}} className={textLink}>
            Back to {moduleMeta(module.id).title}
          </Link>
        </p>
      </Notice>
    );
  }
  return <ItemPage module={module} sel={sel} />;
}

/** ListPage is the module's page: its items, then the rest of its settings. */
function ListPage({ module, go, activity }: { module: Module; go: Go; activity: ReactNode }) {
  const { root, form, forget, swap, add, added, problems } = useSettings();
  const a = useAgents(undefined);
  const ordered = a.listSchema["x-ordered"];
  const rest = useMemo(() => {
    const keys = moduleKeys(root, a.item).filter((k) => k !== a.list);
    const props = Object.fromEntries(properties(root).filter(([k]) => keys.includes(k)));
    return keys.length ? ({ ...root, properties: props, "x-order": keys } as JSONSchema) : undefined;
  }, [root, a.item, a.list]);
  const summary = a.listSchema["x-summary"] ?? [];
  const move = (i: number, to: number) => {
    const items = [...a.values];
    [items[i], items[to]] = [items[to], items[i]];
    form.setFieldValue(a.list, items);
    swap(a.list, i, to);
  };
  const groups = rest ? groupsOf(root, rest) : [];
  // A group without a title is the one of the field it holds.
  const nameOf = (g: { title: string; keys: string[] }) => g.title || label(g.keys[0] ?? "");
  const items = [
    { slug: "group-agents", title: label(a.list) },
    ...groups.map((g) => ({ slug: groupSlug(nameOf(g)), title: nameOf(g) })),
    { slug: "group-activity", title: "Activity" },
  ];
  return (
    <div className="xl:grid xl:grid-cols-[11rem_minmax(0,1fr)] xl:gap-6">
      <SectionNav items={items} />
      <div className="flex min-w-0 flex-col gap-4">
        <Card id="group-agents" className={cardClass}>
          <CardHeader title={label(a.list)} description={a.listSchema.description} />
          <CardInset>
            <ul className={rows}>
              {a.values.map((v, i) => {
                const value = record(v);
                const key = typeof value[a.keyField] === "string" ? (value[a.keyField] as string) : "";
                const unsaved = !key || added.has(`${a.list}[${i}]`);
                // An item not saved has no list, whatever its name is now.
                const chats = unsaved ? undefined : module.allowlists.find((l) => l.name === key)?.chats;
                const path = `${a.list}[${i}]`;
                const inside = problems.filter(
                  (p) => p.path === path || p.path.startsWith(`${path}.`) || p.path.startsWith(`${path}[`),
                );
                const title = titleOf(a.keyField, value) ?? `New ${a.one}`;
                return (
                  // biome-ignore lint/suspicious/noArrayIndexKey: items have no identity until named
                  <li key={i} className="flex items-center gap-1 py-2">
                    <Link
                      to="/modules/$module"
                      params={{ module: module.id }}
                      search={unsaved ? newItemAddress(a.list, i) : itemAddress(a.list, key)}
                      className="hit-target relative flex min-w-0 flex-1 items-center gap-3 rounded-md py-0.5 outline-none focus-visible:ring-2 focus-visible:ring-ring"
                    >
                      <span className="min-w-0 flex-1">
                        <span className="block truncate font-medium text-sm">
                          {title}
                          {Boolean(value.label) && key && (
                            <span className="ml-2 font-mono font-normal text-muted-foreground text-xs">{key}</span>
                          )}
                        </span>
                        <span className="block wrap-anywhere font-mono text-muted-foreground text-xs">
                          {summaryOf(summary, value).join(" · ")}
                        </span>
                        <span className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 empty:hidden">
                          {inside.length > 0 && <RowProblems count={inside.length} />}
                          {badges(root, a.item, value).map((b) => (
                            <Badge key={b} variant="outline">
                              {b}
                            </Badge>
                          ))}
                        </span>
                      </span>
                      {chats !== undefined && (
                        <span className="flex-none text-muted-foreground text-xs tabular">
                          {chats} {chats === 1 ? "chat" : "chats"}
                        </span>
                      )}
                      <ChevronRight className="size-4 flex-none text-muted-foreground" />
                    </Link>
                    {ordered && (
                      <>
                        <Button
                          variant="ghost"
                          size="icon-sm"
                          aria-label={`Move ${title} up`}
                          disabled={i === 0}
                          onClick={() => move(i, i - 1)}
                        >
                          <ArrowUp />
                        </Button>
                        <Button
                          variant="ghost"
                          size="icon-sm"
                          aria-label={`Move ${title} down`}
                          disabled={i === a.values.length - 1}
                          onClick={() => move(i, i + 1)}
                        >
                          <ArrowDown />
                        </Button>
                      </>
                    )}
                    <Button
                      variant="ghost"
                      size="icon-sm"
                      aria-label={`Remove ${title}`}
                      onClick={() => {
                        form.setFieldValue(
                          a.list,
                          a.values.filter((_, at) => at !== i),
                        );
                        forget(a.list, i);
                      }}
                    >
                      <Trash2 />
                    </Button>
                  </li>
                );
              })}
              <li className="py-2">
                <Button
                  variant="ghost"
                  size="sm"
                  onClick={() => {
                    form.setFieldValue(a.list, [...a.values, blank(root, a.item)]);
                    add(`${a.list}[${a.values.length}]`);
                    go(newItemAddress(a.list, a.values.length));
                  }}
                >
                  <Plus /> Add {a.one}
                </Button>
              </li>
            </ul>
          </CardInset>
        </Card>
        {rest && (
          <InGroups value>
            <div className="flex flex-col gap-4">
              {groups.map((g) => (
                <GroupCard key={g.title} group={g} schema={rest} path="" anchored={groupSlug(nameOf(g))} />
              ))}
            </div>
          </InGroups>
        )}
        <PagedAfter module={module}>
          <div id="group-activity" className={cardClass}>
            {activity}
          </div>
        </PagedAfter>
      </div>
    </div>
  );
}

/** SubHeading titles what a group card holds besides its own fields. */
function SubHeading({ title, note }: { title: string; note?: string }) {
  return (
    <div className="flex flex-wrap items-baseline gap-x-2 px-4 pb-1.5">
      <h3 className="font-medium text-muted-foreground text-xs">{title}</h3>
      {note && <p className="text-muted-foreground text-xs">{note}</p>}
    </div>
  );
}

/** ItemPage is one item's settings, a card to a group, each with what the group needs and shares. */
function ItemPage({ module, sel }: { module: Module; sel: NonNullable<Selection> }) {
  const { root, added } = useSettings();
  const a = useAgents(sel);
  const groups = groupsOf(root, a.item);
  const sharing = shared(root, a.item);
  const names = module.allowlists.map((l) => l.name);
  const others = a.values.flatMap((v, i) => (i === a.index ? [] : [titleOf(a.keyField, v) ?? `New ${a.one}`]));
  const plural = label(a.list).toLowerCase();
  // The lists a field claims follow its row.
  const claims = (props: Record<string, JSONSchema>) => (key: string) =>
    claimed(props[key] ?? {}, names).map((name) => {
      const l = module.allowlists.find((x) => x.name === name) as Schemas["Allowlist"];
      return (
        <ListRow
          key={name}
          module={module.id}
          list={name}
          title={l.title}
          doc={l.description}
          empty={listMeta(module.id, l, names.indexOf(name)).empty}
        />
      );
    });
  const ownProps = a.item.properties ?? {};
  const rootProps = root.properties ?? {};
  // An item not saved has no list, whatever its name is now.
  const own = a.unsaved ? undefined : module.allowlists.find((l) => l.name === a.key);
  return (
    <InGroups value>
      <div className="xl:grid xl:grid-cols-[11rem_minmax(0,1fr)] xl:gap-6">
        <GroupNav schema={a.item} path={a.path} />
        <div className="flex min-w-0 flex-col gap-4">
          {groups.map((g, i) => {
            const requires = g.keys.map((k) => ownProps[k]?.["x-requires"]).find(Boolean);
            const keys = sharing.get(g.title) ?? [];
            return (
              <GroupCard
                key={g.title}
                group={g}
                schema={a.item}
                path={a.path}
                locked={added.has(a.path) ? undefined : a.listSchema["x-key"]}
                anchored
                after={claims(ownProps)}
                needs={requires && <Needs module={module.id} requires={requires} own={own?.name} one={a.one} />}
                tail={
                  i === 0 && (
                    <OwnList
                      module={module.id}
                      list={own ? own.name : undefined}
                      title={own?.title ?? a.key}
                      one={a.one}
                    />
                  )
                }
                shared={
                  keys.length > 0 && (
                    <>
                      <SubHeading
                        title={`Shared by all ${plural}`}
                        note={others.length ? `Changing these changes them for ${andList(others)} too.` : undefined}
                      />
                      <CardInset>
                        <FieldList schema={root} path="" keys={keys} after={claims(rootProps)} />
                      </CardInset>
                    </>
                  )
                }
              />
            );
          })}
        </div>
      </div>
    </InGroups>
  );
}

/** Needs says whether the module a feature needs runs, with a link to it,
 * and, for one of its allowlists, how much of where the item answers it covers. */
function Needs({ module, requires, own, one }: { module: string; requires: string; own?: string; one: string }) {
  const [needed, list] = requires.split("/");
  const { data: modules } = useSuspenseQuery(modulesQuery);
  const state = moduleState(modules.find((m) => m.id === needed) as Module);
  const title = moduleMeta(needed ?? "").title;
  return (
    <>
      <SubHeading title="Needs" />
      <CardInset className="mb-3.5">
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1 py-3">
          <span className="font-medium text-sm">{title}</span>
          <span className="inline-flex items-center gap-1.5 text-muted-foreground text-xs">
            <StatusDot tone={state.tone} />
            {state.label}
          </span>
          <Link to="/modules/$module" params={{ module: needed ?? "" }} className={cn(textLink, "ml-auto text-sm")}>
            Open {title}
          </Link>
        </div>
        {needed && list && own && <Coverage module={module} needed={needed} list={list} own={own} one={one} />}
      </CardInset>
    </>
  );
}

/** Coverage says how many of the chats an item answers in a list of another module covers. */
function Coverage({
  module,
  needed,
  list,
  own,
  one,
}: {
  module: string;
  needed: string;
  list: string;
  own: string;
  one: string;
}) {
  const there = useQuery(allowlistQuery(needed, list)).data;
  const here = useQuery(allowlistQuery(module, own)).data;
  if (!there || !here) return null;
  const chats = (here.chats ?? []).map((c) => c.chat);
  const n = covered(
    chats,
    (there.chats ?? []).map((c) => c.chat),
  );
  return (
    <p className={cn("pb-3 text-xs", n < chats.length ? "text-warning-foreground" : "text-muted-foreground")}>
      {coverage(n, chats.length, one)}
    </p>
  );
}

/** OwnList is the allowlist named after an item: where it answers. It exists once the item is saved. */
function OwnList({ module, list, title, one }: { module: string; list?: string; title: string; one: string }) {
  if (!list) {
    return (
      <div className="py-3.5">
        <div className="font-medium text-sm">Where it answers</div>
        <p className="mt-1 text-muted-foreground text-xs">Save the {one} first to choose where it answers.</p>
      </div>
    );
  }
  return (
    <ListRow
      module={module}
      list={list}
      title="Where it answers"
      doc={`The chats on this ${one}'s list.`}
      empty="Nowhere yet. Add the chats it should answer in."
      named={title}
    />
  );
}

/** ListRow is a row of an item's page holding an allowlist, which changes at once, not with a save. */
function ListRow({
  module,
  list,
  title,
  doc,
  empty,
  named,
}: {
  module: string;
  list: string;
  title: string;
  doc?: string;
  empty: string;
  /** named is what changes to the list are said to be to. */
  named?: string;
}) {
  const { id } = useSettings();
  const [picking, setPicking] = useState(false);
  return (
    <Row id={`${id}-list-${list}`} title={title} doc={doc}>
      <div className="rounded-xl border bg-background px-3">
        <AllowlistChats
          module={module}
          list={list}
          title={named ?? title}
          empty={empty}
          picking={picking}
          onPickingChange={setPicking}
        />
      </div>
      <Button variant="ghost" size="sm" className="mt-1" onClick={() => setPicking(true)}>
        <Plus /> Add chats
      </Button>
      <p className="mt-1 text-muted-foreground text-xs">Changes apply at once and are recorded in the event log.</p>
    </Row>
  );
}

/** PagedAfter follows the module's page: the allowlists that neither belong
 * to an item nor sit beside a field, then what the module has to say for itself. */
function PagedAfter({ module, children }: { module: Module; children: ReactNode }) {
  const { root } = useSettings();
  const a = useAgents(undefined);
  const keys = new Set(a.values.map((v) => record(v)[a.keyField]));
  const props = [...properties(root), ...properties(a.item)].map(([, p]) => p);
  return (
    <>
      {module.allowlists.map(
        (l, i) =>
          !keys.has(l.name) &&
          !props.some((p) => claimed(p, [l.name]).length > 0) && (
            <AllowlistCard
              key={l.name}
              module={module.id}
              list={l.name}
              meta={listMeta(module.id, l, i)}
              description={l.description}
            />
          ),
      )}
      {children}
    </>
  );
}
