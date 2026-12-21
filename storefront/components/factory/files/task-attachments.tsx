"use client";

import { ArrowUpIcon, DownloadIcon, FileIcon, FolderIcon, PaperclipIcon, UploadIcon, XIcon } from "lucide-react";
import { useEffect, useRef, useState } from "react";

import { attachFile, detachFile } from "@/app/factory/projects/[id]/board/actions";
import type { Result } from "@/app/factory/projects/[id]/board/actions";
import { contentURL, FilePreview, fmtSize, MAX_UPLOAD, previewKind, type PreviewFile } from "@/components/factory/files/file-preview";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Field, FieldDescription, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Item, ItemActions, ItemContent, ItemDescription, ItemGroup, ItemMedia, ItemTitle } from "@/components/ui/item";
import type { Attachment, FileEntry } from "@/lib/types";

// Project files attached to a task (files.md ADR-F2): attach from the
// project's files, or upload into tasks/{KEY}/ and attach; detach keeps the
// file. run() is the sheet's transition wrapper (shows errors, refreshes).
export function TaskAttachments({
  projectId,
  taskId,
  taskKey,
  attachments,
  disabled,
  run,
}: {
  projectId: string;
  taskId: string;
  taskKey: string;
  attachments: Attachment[];
  disabled: boolean;
  run: (fn: () => Promise<Result | undefined>) => void;
}) {
  const api = `/api/factory/projects/${encodeURIComponent(projectId)}`;
  const [preview, setPreview] = useState<PreviewFile | null>(null);
  const [picking, setPicking] = useState(false);
  const [uploading, setUploading] = useState("");
  const inputRef = useRef<HTMLInputElement>(null);
  const busy = disabled || Boolean(uploading);

  // Upload goes browser → factory (past Next's body limit), then attaches.
  function upload(list: FileList) {
    const picked = [...list];
    run(async () => {
      try {
        return await uploadAll(picked);
      } finally {
        setUploading("");
      }
    });
  }

  async function uploadAll(picked: File[]): Promise<Result | undefined> {
    for (const [i, f] of picked.entries()) {
      setUploading(`Uploading ${f.name} (${i + 1} of ${picked.length})…`);
      if (f.size > MAX_UPLOAD) return { error: `${f.name} is larger than 100 MB.` };
      const path = `tasks/${taskKey}/${f.name}`;
      let res;
      try {
        res = await fetch(`${api}/files?path=${encodeURIComponent(path)}`, {
          method: "PUT",
          body: f,
          headers: { "content-type": f.type || "application/octet-stream" },
          credentials: "same-origin",
        });
      } catch {
        return { error: `${f.name}: the upload was interrupted.` };
      }
      if (res.status === 401) {
        window.location.assign("/");
        return;
      }
      if (res.status === 409)
        return {
          error: `${path} already exists. Attach it from the project's files instead.`,
        };
      if (!res.ok)
        return {
          error: `${f.name}: ${(await res.text()).trim() || `error ${res.status}`}.`,
        };
      const att = await attachFile(projectId, taskId, path);
      if (att.error) return att;
    }
  }

  return (
    <Field>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <FieldLabel id="task-attachments-label">Attachments</FieldLabel>
        <div className="flex gap-1">
          <Button variant="outline" size="sm" disabled={busy} onClick={() => setPicking(true)}>
            <PaperclipIcon data-icon="inline-start" />
            Attach
          </Button>
          <Button variant="outline" size="sm" disabled={busy} onClick={() => inputRef.current?.click()}>
            <UploadIcon data-icon="inline-start" />
            Upload
          </Button>
          <Input
            ref={inputRef}
            type="file"
            multiple
            className="hidden" // opened by the Upload button; sr-only + w-full overflowed the sheet
            tabIndex={-1}
            aria-label="Upload and attach files"
            onChange={(e) => {
              const list = e.currentTarget.files;
              if (list?.length) upload(list);
              e.currentTarget.value = "";
            }}
          />
        </div>
      </div>
      {attachments.length > 0 ? (
        <ItemGroup aria-labelledby="task-attachments-label" className="gap-1">
          {attachments.map((a) => (
            <Item key={a.path} role="listitem" variant="outline" size="sm">
              <ItemMedia variant="icon">
                <FileIcon />
              </ItemMedia>
              <ItemContent className="min-w-0">
                <ItemTitle className="w-full">
                  {!a.missing && previewKind(a.name) ? (
                    <Button
                      variant="link"
                      className="h-auto truncate p-0 font-medium text-foreground"
                      onClick={() => setPreview(a)}
                    >
                      {a.name}
                    </Button>
                  ) : (
                    <span className="truncate">{a.name}</span>
                  )}
                  {a.missing && <Badge variant="destructive">missing</Badge>}
                </ItemTitle>
                <ItemDescription className="truncate">
                  {a.path}
                  {!a.missing && ` · ${fmtSize(a.size)}`}
                </ItemDescription>
              </ItemContent>
              <ItemActions>
                {!a.missing && (
                  <Button
                    variant="ghost"
                    size="icon-sm"
                    render={<a href={contentURL(api, a.path)} download={a.name} />}
                    nativeButton={false}
                    aria-label={`Download ${a.name}`}
                  >
                    <DownloadIcon />
                  </Button>
                )}
                <Button
                  variant="ghost"
                  size="icon-sm"
                  disabled={busy}
                  aria-label={`Detach ${a.name}`}
                  onClick={() => run(() => detachFile(projectId, taskId, a.path))}
                >
                  <XIcon />
                </Button>
              </ItemActions>
            </Item>
          ))}
        </ItemGroup>
      ) : null}
      <FieldDescription aria-live="polite">
        {uploading ||
          (attachments.length
            ? "Detaching keeps the file in the project's files. Agents working this task can download these."
            : `No files attached. Uploads go to tasks/${taskKey}/ in the project's files.`)}
      </FieldDescription>

      <FilePreview api={api} file={preview} onClose={() => setPreview(null)} />
      <FilePicker
        api={api}
        open={picking}
        attached={new Set(attachments.map((a) => a.path))}
        onClose={() => setPicking(false)}
        onPick={(path) => {
          setPicking(false);
          run(() => attachFile(projectId, taskId, path));
        }}
      />
    </Field>
  );
}

// Browse the project's files (GET …/files?prefix=) and pick one.
function FilePicker({
  api,
  open,
  attached,
  onClose,
  onPick,
}: {
  api: string;
  open: boolean;
  attached: Set<string>;
  onClose: () => void;
  onPick: (path: string) => void;
}) {
  const [prefix, setPrefix] = useState("");
  const [list, setList] = useState<{ folders: FileEntry[]; files: FileEntry[]; error: string | null; loading: boolean }>({
    folders: [],
    files: [],
    error: null,
    loading: true,
  });

  useEffect(() => {
    if (!open) return;
    const ctl = new AbortController();
    setList((l) => ({ ...l, loading: true }));
    fetch(`${api}/files?prefix=${encodeURIComponent(prefix)}`, {
      credentials: "same-origin",
      signal: ctl.signal,
    })
      .then((r) => (r.ok ? r.json() : Promise.reject(new Error(String(r.status)))))
      .then((d: { folders: FileEntry[]; files: FileEntry[] }) =>
        setList({
          folders: d.folders,
          files: d.files,
          error: null,
          loading: false,
        }),
      )
      .catch(
        (e) =>
          e.name !== "AbortError" &&
          setList({
            folders: [],
            files: [],
            error: "Couldn't load the files.",
            loading: false,
          }),
      );
    return () => ctl.abort();
  }, [api, prefix, open]);

  const up = prefix.includes("/") ? prefix.slice(0, prefix.lastIndexOf("/")) : "";
  const empty = !list.loading && !list.error && list.folders.length + list.files.length === 0;

  return (
    <Dialog open={open} onOpenChange={(o) => !o && (onClose(), setPrefix(""))}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Attach a project file</DialogTitle>
          <DialogDescription className="break-all">{prefix ? `In ${prefix}` : "Top level"}</DialogDescription>
        </DialogHeader>
        <ItemGroup className="max-h-[50vh] gap-1 overflow-y-auto" aria-busy={list.loading}>
          {prefix && (
            <div role="listitem">
              <Item size="sm" render={<button type="button" onClick={() => setPrefix(up)} />}>
                <ItemMedia variant="icon">
                  <ArrowUpIcon />
                </ItemMedia>
                <ItemContent>
                  <ItemTitle>Up</ItemTitle>
                </ItemContent>
              </Item>
            </div>
          )}
          {list.folders.map((f) => (
            <div role="listitem" key={`d:${f.path}`}>
              <Item size="sm" render={<button type="button" onClick={() => setPrefix(f.path)} />}>
                <ItemMedia variant="icon">
                  <FolderIcon />
                </ItemMedia>
                <ItemContent>
                  <ItemTitle>{f.name}</ItemTitle>
                </ItemContent>
              </Item>
            </div>
          ))}
          {list.files.map((f) => {
            const done = attached.has(f.path);
            return (
              <div role="listitem" key={`f:${f.path}`}>
                <Item
                  size="sm"
                  render={<button type="button" disabled={done} onClick={() => onPick(f.path)} />}
                  className="disabled:opacity-50"
                >
                  <ItemMedia variant="icon">
                    <FileIcon />
                  </ItemMedia>
                  <ItemContent>
                    <ItemTitle>{f.name}</ItemTitle>
                    <ItemDescription>{done ? "Already attached" : fmtSize(f.size ?? 0)}</ItemDescription>
                  </ItemContent>
                </Item>
              </div>
            );
          })}
        </ItemGroup>
        {list.loading && <p className="text-sm text-muted-foreground">Loading…</p>}
        {list.error && <p className="text-sm text-destructive">{list.error}</p>}
        {empty && <p className="text-sm text-muted-foreground">This folder is empty.</p>}
      </DialogContent>
    </Dialog>
  );
}
