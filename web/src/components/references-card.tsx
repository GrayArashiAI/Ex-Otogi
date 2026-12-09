import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useBlocker } from "@tanstack/react-router";
import { Trash2, Upload } from "lucide-react";
import { type DragEvent, type KeyboardEvent, useEffect, useRef, useState } from "react";
import { Card, CardHeader } from "@/components/card";
import { LoadError } from "@/components/load-error";
import { Notice } from "@/components/notice";
import { Picture } from "@/components/picture";
import { Empty, type Pending, Thumbnail, UploadCell } from "@/components/stickers-card";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogClose,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogPopup,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog";
import { Skeleton } from "@/components/ui/skeleton";
import { Textarea } from "@/components/ui/textarea";
import { toastManager } from "@/components/ui/toast";
import { accepted, size } from "@/lib/stickers";
import { cn } from "@/lib/utils";
import { modulesQuery } from "@/queries/modules";
import {
  describeReference,
  type Reference,
  referencesQuery,
  referenceURL,
  removeReference,
  uploadReference,
} from "@/queries/references";

const cells = "grid grid-cols-[repeat(auto-fill,minmax(13rem,1fr))] items-start gap-x-3 gap-y-5";

/** ReferencesCard manages the media module's reference pictures: pictures
 * that show who or what to recognize in the pictures people send, each with
 * what it shows, written under it. */
export function ReferencesCard() {
  const { data: modules } = useQuery(modulesQuery);
  const running = modules?.find((m) => m.id === "media")?.running ?? false;
  const list = useQuery({ ...referencesQuery, enabled: running });
  const queryClient = useQueryClient();
  const [drafts, setDrafts] = useState<Record<number, string>>({});
  const [uploads, setUploads] = useState<Pending[]>([]);
  const [uploading, setUploading] = useState(false);
  const [dragging, setDragging] = useState(false);
  const [focus, setFocus] = useState<number>();
  const fileRef = useRef<HTMLInputElement>(null);

  const references = list.data?.references ?? [];
  // Drafts of pictures removed meanwhile, here or elsewhere, leave nothing
  // to save.
  const dirty = references.some((r) => drafts[r.id] !== undefined);
  const setDraft = (id: number, description: string | undefined) =>
    setDrafts(({ [id]: _, ...rest }) => (description === undefined ? rest : { ...rest, [id]: description }));

  // Every file goes to the media module, which tells pictures by their
  // content: one it does not keep stays at the grid's end with its reason.
  // The first one kept takes the focus, for its description.
  const keep = async (files: File[]) => {
    if (files.length === 0) {
      return;
    }
    const batch = files.map((f, i) => ({
      file: f,
      upload: {
        key: `${Date.now()}-${i}-${f.name}`,
        name: f.name,
        preview: f.type.startsWith("image/") ? URL.createObjectURL(f) : undefined,
      },
    }));
    setUploads((u) => [...u, ...batch.map((b) => b.upload)]);
    setUploading(true);
    let first = true;
    for (const { file, upload } of batch) {
      try {
        const kept = await uploadReference(file);
        if (upload.preview) {
          URL.revokeObjectURL(upload.preview);
        }
        setUploads((u) => u.filter((x) => x.key !== upload.key));
        await queryClient.invalidateQueries({ queryKey: referencesQuery.queryKey });
        if (first) {
          first = false;
          setFocus(kept.id);
        }
      } catch (err) {
        const refused = err instanceof Error ? err.message : String(err);
        setUploads((u) => u.map((x) => (x.key === upload.key ? { ...x, refused } : x)));
      }
    }
    setUploading(false);
  };

  const leaving = useBlocker({
    shouldBlockFn: ({ current: here, next: there }) => (dirty || uploading) && here.pathname !== there.pathname,
    enableBeforeUnload: () => dirty || uploading,
    withResolver: true,
  });

  const onDrop = (e: DragEvent) => {
    e.preventDefault();
    setDragging(false);
    if (running) {
      void keep([...e.dataTransfer.files]);
    }
  };

  if (!modules) {
    return null;
  }
  const total = references.reduce((sum, r) => sum + r.bytes, 0);
  const upload = (
    <Button size="sm" onClick={() => fileRef.current?.click()}>
      <Upload /> Upload
    </Button>
  );
  return (
    <Card
      className={cn("relative", dragging && "outline-2 outline-ring outline-dashed outline-offset-2")}
      onDragOver={(e) => {
        if (running && e.dataTransfer.types.includes("Files")) {
          e.preventDefault();
          setDragging(true);
        }
      }}
      onDragLeave={(e) => {
        if (!e.currentTarget.contains(e.relatedTarget as Node | null)) {
          setDragging(false);
        }
      }}
      onDrop={onDrop}
    >
      <CardHeader
        title="Reference pictures"
        note={
          list.data && references.length > 0
            ? `${references.length} ${references.length === 1 ? "picture" : "pictures"} · ${size(total)}`
            : undefined
        }
        description="Pictures of who or what to recognize in the pictures people send, such as the agent herself. Write under each what it shows."
      >
        {running && list.data && upload}
      </CardHeader>
      <input
        ref={fileRef}
        type="file"
        multiple
        accept={accepted.join(",")}
        className="hidden"
        onChange={(e) => {
          void keep([...(e.target.files ?? [])]);
          e.target.value = "";
        }}
      />
      {dragging && (
        <div className="pointer-events-none absolute inset-0 z-10 flex items-center justify-center rounded-2xl bg-background/72 font-medium text-sm">
          Drop to upload
        </div>
      )}
      <div className="mx-3.5 mb-3.5">
        {!running ? (
          <Notice tone="warning" title="The media module isn't running, so its reference pictures can't be shown">
            <p className="mt-0.5">Turn it on at the top of this page.</p>
          </Notice>
        ) : list.error && !list.data ? (
          <LoadError what="the reference pictures" error={list.error} retry={() => void list.refetch()} />
        ) : !list.data ? (
          <div className={cells}>
            {Array.from({ length: 3 }, (_, i) => (
              // biome-ignore lint/suspicious/noArrayIndexKey: placeholders have nothing else to tell them apart
              <Skeleton key={i} className="aspect-[3/4] rounded-xl" />
            ))}
          </div>
        ) : (
          <div className={cells}>
            {references.length === 0 && uploads.length === 0 && (
              <Empty>
                <p className="max-w-md text-muted-foreground text-sm">
                  No reference pictures yet. Upload PNG, JPEG, GIF, or WebP pictures of who or what to recognize, then
                  write under each what it shows.
                </p>
                {upload}
              </Empty>
            )}
            {references.map((r) => (
              <Tile
                key={r.id}
                reference={r}
                draft={drafts[r.id]}
                setDraft={(description) => setDraft(r.id, description)}
                focus={focus === r.id}
                onFocused={() => setFocus(undefined)}
                onRemoved={() => setDraft(r.id, undefined)}
              />
            ))}
            {uploads.map((u) => (
              <UploadCell
                key={u.key}
                upload={u}
                busy="Uploading…"
                onDismiss={() => setUploads((all) => all.filter((x) => x.key !== u.key))}
              />
            ))}
          </div>
        )}
      </div>
      <Dialog open={leaving.status === "blocked"} onOpenChange={(open) => !open && leaving.reset?.()}>
        <DialogPopup className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>Leave this page?</DialogTitle>
            <DialogDescription>
              {uploading
                ? "Pictures are still uploading, and leaving stops them."
                : "Some reference pictures have descriptions not saved, and leaving discards them."}
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <DialogClose render={<Button variant="ghost" />}>Stay</DialogClose>
            <Button variant="destructive" onClick={() => leaving.proceed?.()}>
              Leave
            </Button>
          </DialogFooter>
        </DialogPopup>
      </Dialog>
    </Card>
  );
}

/** Tile is one reference picture: the picture, larger on a press, what is
 * known of it, its description to write, saved with Save or Ctrl+Enter, and
 * a way to remove it. With focus, its description takes the focus once. */
function Tile({
  reference: r,
  draft,
  setDraft,
  focus,
  onFocused,
  onRemoved,
}: {
  reference: Reference;
  draft: string | undefined;
  setDraft: (description: string | undefined) => void;
  focus: boolean;
  onFocused: () => void;
  onRemoved: () => void;
}) {
  const queryClient = useQueryClient();
  const refresh = () => queryClient.invalidateQueries({ queryKey: referencesQuery.queryKey });
  const description = draft ?? r.description;
  const changed = draft !== undefined && draft !== r.description;
  const textRef = useRef<HTMLTextAreaElement>(null);
  useEffect(() => {
    if (focus) {
      textRef.current?.focus();
      textRef.current?.scrollIntoView({ block: "nearest", behavior: "smooth" });
      onFocused();
    }
  }, [focus, onFocused]);
  const save = useMutation({
    mutationFn: () => describeReference(r.id, description),
    onSuccess: () => {
      setDraft(undefined);
      toastManager.add({ type: "success", title: `Reference picture ${r.id}'s description saved` });
    },
    onSettled: refresh,
  });
  const remove = useMutation({
    mutationFn: () => removeReference(r.id),
    onSuccess: () => {
      toastManager.add({ type: "success", title: `Removed reference picture ${r.id}` });
      onRemoved();
    },
    onSettled: refresh,
  });
  const onKey = (e: KeyboardEvent) => {
    if ((e.ctrlKey || e.metaKey) && e.key === "Enter" && changed) {
      e.preventDefault();
      save.mutate();
    }
  };
  return (
    <div className="flex flex-col gap-1.5 p-1.5">
      <Dialog>
        <DialogTrigger
          className="mx-auto w-full max-w-56 cursor-zoom-in rounded-lg outline-none focus-visible:ring-2 focus-visible:ring-ring"
          aria-label={`Show reference picture ${r.id} larger`}
        >
          <Thumbnail src={referenceURL(r.id)} />
        </DialogTrigger>
        <Picture src={referenceURL(r.id)} />
      </Dialog>
      <div className="flex items-center gap-1 ps-0.5 text-muted-foreground text-xs">
        <span className="min-w-0 flex-1 truncate">
          <span className="font-mono text-foreground tabular">#{r.id}</span> ·{" "}
          {r.media_type.replace("image/", "").toUpperCase()} · {size(r.bytes)}
        </span>
        <Dialog>
          <DialogTrigger
            render={<Button variant="ghost" size="icon-xs" aria-label={`Remove reference picture ${r.id}`} />}
          >
            <Trash2 />
          </DialogTrigger>
          <DialogPopup className="sm:max-w-md">
            <DialogHeader>
              <DialogTitle>Remove reference picture {r.id}?</DialogTitle>
              <DialogDescription>
                The picture and its description go, and its number is not used again.
              </DialogDescription>
            </DialogHeader>
            {remove.error && <p className="px-6 text-destructive-foreground text-sm">{remove.error.message}</p>}
            <DialogFooter>
              <DialogClose render={<Button variant="ghost" />}>Keep it</DialogClose>
              <Button variant="destructive" loading={remove.isPending} onClick={() => remove.mutate()}>
                Remove
              </Button>
            </DialogFooter>
          </DialogPopup>
        </Dialog>
      </div>
      <Textarea
        ref={textRef}
        aria-label={`What reference picture ${r.id} shows`}
        value={description}
        placeholder="Who or what it shows, and how it's drawn"
        onChange={(e) => setDraft(e.target.value === r.description ? undefined : e.target.value)}
        onKeyDown={onKey}
        rows={2}
        className="[&_textarea]:field-sizing-content [&_textarea]:max-h-40"
        aria-invalid={save.isError || undefined}
      />
      {save.error ? (
        <p className="px-0.5 text-destructive-foreground text-xs">{save.error.message}</p>
      ) : (
        !description && (
          <p className="px-0.5 text-warning-foreground text-xs">Without a description, it says nothing of who it is.</p>
        )
      )}
      {draft !== undefined && (
        <div className="flex gap-2">
          <Button size="xs" disabled={!changed} loading={save.isPending} onClick={() => save.mutate()}>
            Save
          </Button>
          <Button size="xs" variant="ghost" onClick={() => setDraft(undefined)}>
            Revert
          </Button>
        </div>
      )}
    </div>
  );
}
