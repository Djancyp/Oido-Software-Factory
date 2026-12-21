"use client";

import { DownloadIcon, EllipsisIcon, EyeIcon, FileIcon, FolderIcon, FolderPlusIcon, PencilIcon, Trash2Icon, UploadIcon } from "lucide-react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { Fragment, useEffect, useRef, useState, useTransition } from "react";

import { createFolder, deleteFile, moveFile } from "@/app/factory/projects/[id]/board/actions";
import { contentURL, FilePreview, fmtSize, MAX_UPLOAD, previewKind } from "@/components/factory/files/file-preview";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import {
  Breadcrumb,
  BreadcrumbItem,
  BreadcrumbLink,
  BreadcrumbList,
  BreadcrumbPage,
  BreadcrumbSeparator,
} from "@/components/ui/breadcrumb";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Field, FieldDescription, FieldError, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Item, ItemActions, ItemContent, ItemMedia, ItemTitle } from "@/components/ui/item";
import { Switch } from "@/components/ui/switch";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import type { FileEntry } from "@/lib/types";

// A row on the page; stat is filled in while a delete is being confirmed.
type Stat = { error?: boolean; files?: number; attached?: number; too_many?: boolean };
type Entry = FileEntry & { folder?: boolean; stat?: Stat };

// Local time, formatted in the browser only (the server's zone would be wrong).
function When({ iso }: { iso: string }) {
  const [text, setText] = useState("");
  useEffect(() => setText(new Date(iso).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" })), [iso]);
  return <time dateTime={iso}>{text}</time>;
}

// Project files (docs/architecture/files.md). Every member can browse, make
// folders, upload, download, preview, rename/move and delete (folders with
// everything in them, after a counted confirmation). Uploads go from the browser to the
// factory through Traefik (session cookie), so no file passes through Next.
export function ProjectFiles({
  projectId,
  prefix,
  folders,
  files,
}: {
  projectId: string;
  prefix: string;
  folders: FileEntry[];
  files: FileEntry[];
}) {
  const router = useRouter();
  const [pending, start] = useTransition();
  const [errors, setErrors] = useState<string[]>([]);
  const [progress, setProgress] = useState("");
  const [replace, setReplace] = useState(false);
  const [folderOpen, setFolderOpen] = useState(false);
  const [folderError, setFolderError] = useState<string | null>(null);
  const [toDelete, setToDelete] = useState<Entry | null>(null);
  const [toMove, setToMove] = useState<Entry | null>(null);
  const [moveError, setMoveError] = useState<string | null>(null);
  const [preview, setPreview] = useState<FileEntry | null>(null);
  const uploadInput = useRef<HTMLInputElement>(null);

  const api = `/api/factory/projects/${encodeURIComponent(projectId)}`;
  const here = (p: string) => `/factory/projects/${encodeURIComponent(projectId)}/files${p ? `?prefix=${encodeURIComponent(p)}` : ""}`;
  const join = (name: string) => (prefix ? `${prefix}/${name}` : name);
  const crumbs = prefix ? prefix.split("/") : [];

  // What a delete takes (files, and how many are attached to tasks), so the
  // confirmation can say it before anything goes.
  async function askDelete(entry: Entry) {
    setToDelete(entry);
    let stat: Stat = { error: true };
    try {
      const res = await fetch(`${api}/files/stat?path=${encodeURIComponent(entry.path)}`, { credentials: "same-origin" });
      if (res.status === 401) {
        window.location.assign("/");
        return;
      }
      if (res.ok) stat = await res.json();
    } catch {}
    setToDelete((cur) => (cur?.path === entry.path ? { ...cur, stat } : cur));
  }

  const actions = (entry: Entry) => (
    <DropdownMenu>
      <DropdownMenuTrigger render={<Button variant="ghost" size="icon-sm" />} aria-label={`Actions for ${entry.name}`}>
        <EllipsisIcon />
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="min-w-40">
        {!entry.folder && previewKind(entry.name) && (
          <DropdownMenuItem onClick={() => setPreview(entry)}>
            <EyeIcon />
            Preview
          </DropdownMenuItem>
        )}
        <DropdownMenuItem onClick={() => (setMoveError(null), setToMove(entry))}>
          <PencilIcon />
          Rename or move…
        </DropdownMenuItem>
        <DropdownMenuSeparator />
        <DropdownMenuItem variant="destructive" onClick={() => askDelete(entry)}>
          <Trash2Icon />
          Delete…
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );

  async function upload(list: FileList) {
    const picked = [...list];
    const failed: string[] = [];
    let uploaded = 0;
    for (const [i, f] of picked.entries()) {
      setProgress(`Uploading ${f.name} (${i + 1} of ${picked.length})… ${uploaded} uploaded.`);
      if (f.size > MAX_UPLOAD) {
        failed.push(`${f.name}: larger than 100 MB.`);
        continue;
      }
      try {
        const res = await fetch(`${api}/files?path=${encodeURIComponent(join(f.name))}${replace ? "&overwrite=1" : ""}`, {
          method: "PUT",
          body: f,
          headers: { "content-type": f.type || "application/octet-stream" },
          credentials: "same-origin",
        });
        if (res.status === 401) return window.location.assign("/");
        if (!res.ok) failed.push(`${f.name}: ${(await res.text()).trim() || `error ${res.status}`}.`);
        else uploaded++;
      } catch {
        failed.push(`${f.name}: the upload was interrupted.`);
      }
    }
    setErrors(failed);
    setProgress(
      failed.length
        ? `${uploaded} of ${picked.length} files uploaded; ${failed.length} failed.`
        : `Uploaded ${picked.length} file${picked.length === 1 ? "" : "s"}.`,
    );
    router.refresh();
  }

  return (
    <div className="mx-auto flex w-full max-w-5xl flex-col gap-5">
      <header className="flex flex-col gap-3">
        <div className="flex min-w-0 flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
          <div className="min-w-0">
            <h1 className="text-2xl font-semibold tracking-tight">Project Files</h1>
            <Breadcrumb className="mt-2">
              <BreadcrumbList>
                <BreadcrumbItem>
                  {crumbs.length ? <BreadcrumbLink render={<Link href={here("")} />}>Files</BreadcrumbLink> : <BreadcrumbPage>Files</BreadcrumbPage>}
                </BreadcrumbItem>
                {crumbs.map((c, i) => (
                  <Fragment key={i}>
                    <BreadcrumbSeparator />
                    <BreadcrumbItem>
                      {i === crumbs.length - 1 ? (
                        <BreadcrumbPage className="max-w-48 truncate">{c}</BreadcrumbPage>
                      ) : (
                        <BreadcrumbLink
                          className="max-w-32 truncate"
                          render={<Link href={here(crumbs.slice(0, i + 1).join("/"))} />}
                        >
                          {c}
                        </BreadcrumbLink>
                      )}
                    </BreadcrumbItem>
                  </Fragment>
                ))}
              </BreadcrumbList>
            </Breadcrumb>
          </div>
          <div className="flex shrink-0 gap-2">
            <Button variant="outline" onClick={() => (setFolderError(null), setFolderOpen(true))}>
              <FolderPlusIcon data-icon="inline-start" />
              New folder
            </Button>
            <Button onClick={() => uploadInput.current?.click()} disabled={pending}>
              <UploadIcon data-icon="inline-start" />
              Upload
            </Button>
          </div>
        </div>
      </header>

      <section aria-label="Upload files" className="rounded-xl border bg-muted/20 p-3 sm:p-4">
        <div className="flex flex-col gap-3">
          <Field data-invalid={errors.length ? true : undefined}>
            <FieldLabel htmlFor="file-upload">Upload files{prefix ? ` to ${prefix}` : ""}</FieldLabel>
            <Input
              ref={uploadInput}
              id="file-upload"
              type="file"
              multiple
              className="bg-background"
              disabled={pending}
              onChange={(e) => {
                const list = e.currentTarget.files;
                const input = e.currentTarget;
                if (list?.length)
                  start(async () => {
                    await upload(list);
                    input.value = "";
                  });
              }}
            />
            <FieldDescription aria-live="polite" className={errors.length ? "text-destructive" : progress ? "text-foreground" : undefined}>
              {progress || "Up to 100 MB per file."}
            </FieldDescription>
            {errors.length > 0 && <FieldError errors={errors.map((message) => ({ message }))} />}
          </Field>
          <Field orientation="horizontal">
            <Switch id="file-replace" checked={replace} onCheckedChange={setReplace} disabled={pending} />
            <FieldLabel htmlFor="file-replace" className="font-normal">
              Replace files with the same name
            </FieldLabel>
          </Field>
        </div>
      </section>

      {folders.length + files.length === 0 ? (
        <Empty className="border">
          <EmptyHeader>
            <EmptyMedia variant="icon">
              <FolderIcon />
            </EmptyMedia>
            <EmptyTitle>{prefix ? "This folder is empty" : "No files yet"}</EmptyTitle>
            <EmptyDescription>Upload files or create a folder to get started.</EmptyDescription>
          </EmptyHeader>
        </Empty>
      ) : (
        <>
          <div className="hidden overflow-hidden rounded-xl border md:block">
            <Table aria-label={`Files in ${prefix || "the top-level folder"}`}>
              <TableHeader>
                <TableRow>
                  <TableHead scope="col">Name</TableHead>
                  <TableHead scope="col" className="w-28 text-right">Size</TableHead>
                  <TableHead scope="col" className="w-48">Modified</TableHead>
                  <TableHead scope="col" className="w-24">
                    <span className="sr-only">Actions</span>
                  </TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {folders.map((f) => (
                  <TableRow key={`d:${f.path}`}>
                    <TableCell className="whitespace-normal">
                      <Link href={here(f.path)} className="flex min-w-0 items-center gap-2 font-medium hover:underline">
                        <FolderIcon className="size-4 shrink-0 text-muted-foreground" aria-hidden />
                        <span className="break-words">{f.name}</span>
                      </Link>
                    </TableCell>
                    <TableCell />
                    <TableCell />
                    <TableCell className="text-right">{actions({ ...f, folder: true })}</TableCell>
                  </TableRow>
                ))}
                {files.map((f) => (
                  <TableRow key={`f:${f.path}`}>
                    <TableCell className="whitespace-normal">
                      {previewKind(f.name) ? (
                        <Button variant="link" onClick={() => setPreview(f)} className="h-auto min-w-0 justify-start p-0 text-left font-normal whitespace-normal text-foreground">
                          <FileIcon className="shrink-0 text-muted-foreground" aria-hidden />
                          <span className="break-words">{f.name}</span>
                        </Button>
                      ) : (
                        <span className="flex min-w-0 items-center gap-2">
                          <FileIcon className="size-4 shrink-0 text-muted-foreground" aria-hidden />
                          <span className="break-words">{f.name}</span>
                        </span>
                      )}
                    </TableCell>
                    <TableCell className="text-right tabular-nums">{fmtSize(f.size ?? 0)}</TableCell>
                    <TableCell className="text-muted-foreground">{f.modified && <When iso={f.modified} />}</TableCell>
                    <TableCell className="text-right">
                      <Button
                        variant="ghost"
                        size="icon-sm"
                        render={<a href={contentURL(api, f.path)} download={f.name} />}
                        nativeButton={false}
                        aria-label={`Download ${f.name}`}
                      >
                        <DownloadIcon />
                      </Button>
                      {actions(f)}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>

          <div role="list" className="flex flex-col gap-2 md:hidden" aria-label={`Files in ${prefix || "the top-level folder"}`}>
            {folders.map((f) => (
              <Item key={`d:${f.path}`} variant="outline" size="sm" role="listitem" className="min-w-0">
                <ItemMedia variant="icon">
                  <FolderIcon />
                </ItemMedia>
                <ItemContent className="min-w-0">
                  <ItemTitle>
                    <Link href={here(f.path)} className="block truncate font-medium hover:underline">
                      {f.name}
                    </Link>
                  </ItemTitle>
                </ItemContent>
                <ItemActions>{actions({ ...f, folder: true })}</ItemActions>
              </Item>
            ))}
            {files.map((f) => (
              <Item key={`f:${f.path}`} variant="outline" size="sm" role="listitem" className="min-w-0">
                <ItemMedia variant="icon">
                  <FileIcon />
                </ItemMedia>
                <ItemContent className="min-w-0">
                  <ItemTitle>
                    {previewKind(f.name) ? (
                      <Button
                        variant="link"
                        onClick={() => setPreview(f)}
                        className="h-auto max-w-full justify-start p-0 text-left font-medium whitespace-normal text-foreground"
                      >
                        <span className="break-words">{f.name}</span>
                      </Button>
                    ) : (
                      <span className="block break-words">{f.name}</span>
                    )}
                  </ItemTitle>
                  <div className="mt-0.5 flex flex-wrap gap-x-2 text-xs text-muted-foreground">
                    <span className="tabular-nums">{fmtSize(f.size ?? 0)}</span>
                    {f.modified && <When iso={f.modified} />}
                  </div>
                </ItemContent>
                <ItemActions>
                  <Button
                    variant="ghost"
                    size="icon-sm"
                    render={<a href={contentURL(api, f.path)} download={f.name} />}
                    nativeButton={false}
                    aria-label={`Download ${f.name}`}
                  >
                    <DownloadIcon />
                  </Button>
                  {actions(f)}
                </ItemActions>
              </Item>
            ))}
          </div>
        </>
      )}

      <Dialog open={folderOpen} onOpenChange={setFolderOpen}>
        <DialogContent>
          <form
            className="contents"
            onSubmit={(e) => {
              e.preventDefault();
              const name = String(new FormData(e.currentTarget).get("name") ?? "").trim();
              if (!name) return;
              start(async () => {
                const res = await createFolder(projectId, join(name));
                if (res.error) setFolderError(res.error);
                else setFolderOpen(false);
              });
            }}
          >
            <DialogHeader>
              <DialogTitle>New folder</DialogTitle>
              <DialogDescription>{prefix ? `Inside ${prefix}.` : "At the top level."} Use “/” to create nested folders.</DialogDescription>
            </DialogHeader>
            <Field data-invalid={folderError ? true : undefined}>
              <FieldLabel htmlFor="folder-name">Name</FieldLabel>
              <Input id="folder-name" name="name" maxLength={255} autoComplete="off" autoFocus aria-invalid={folderError ? true : undefined} />
              <FieldError>{folderError}</FieldError>
            </Field>
            <DialogFooter>
              <Button type="submit" disabled={pending}>
                Create
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      <Dialog open={Boolean(toMove)} onOpenChange={(o) => !o && setToMove(null)}>
        <DialogContent>
          <form
            className="contents"
            onSubmit={(e) => {
              e.preventDefault();
              const to = String(new FormData(e.currentTarget).get("to") ?? "").trim().replace(/^\/+|\/+$/g, "");
              if (!toMove || !to || to === toMove.path) return setToMove(null);
              const from = toMove.path;
              start(async () => {
                const res = await moveFile(projectId, from, to);
                if (res.error) setMoveError(res.error);
                else setToMove(null);
              });
            }}
          >
            <DialogHeader>
              <DialogTitle>Rename or move {toMove?.folder ? "folder" : "file"}</DialogTitle>
              <DialogDescription>
                Change the name to rename it, or the folders before it to move it.
                {toMove?.folder && " Everything inside moves too."} Task attachments follow.
              </DialogDescription>
            </DialogHeader>
            <Field data-invalid={moveError ? true : undefined}>
              <FieldLabel htmlFor="move-to">Path</FieldLabel>
              <Input
                id="move-to"
                name="to"
                key={toMove?.path}
                defaultValue={toMove?.path}
                maxLength={512}
                autoComplete="off"
                autoFocus
                aria-invalid={moveError ? true : undefined}
              />
              <FieldError>{moveError}</FieldError>
            </Field>
            <DialogFooter>
              <Button type="submit" disabled={pending}>
                {pending ? "Moving…" : "Save"}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      <FilePreview api={api} file={preview} onClose={() => setPreview(null)} />

      <AlertDialog open={Boolean(toDelete)} onOpenChange={(o) => !o && setToDelete(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Delete {toDelete?.folder ? "folder" : "file"} “{toDelete?.name}”?</AlertDialogTitle>
            <AlertDialogDescription>{deleteText(toDelete)}</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={pending || !toDelete?.stat || toDelete.stat.error || toDelete.stat.too_many}
              onClick={() => {
                const target = toDelete;
                if (!target) return;
                setToDelete(null);
                start(async () => {
                  const res = await deleteFile(projectId, target.path, target.folder);
                  setErrors(res.error ? [`${target.name}: ${res.error}`] : []);
                });
              }}
            >
              Delete
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}

const plural = (n: number, word: string) => `${n.toLocaleString()} ${word}${n === 1 ? "" : "s"}`;

function deleteText(t: Entry | null) {
  if (!t) return "";
  const st = t.stat;
  if (!st) return "Checking what it holds…";
  if (st.error) return "Couldn't check what it holds. Close this and try again.";
  if (st.too_many) return "It holds more than 10,000 files. Delete its subfolders first.";
  // file: rows = tasks it is attached to; folder: attachments of files inside
  const attached = !st.attached
    ? ""
    : t.folder
      ? ` ${plural(st.attached, "attachment")} on tasks will be removed.`
      : ` It is attached to ${plural(st.attached, "task")} and will be detached.`;
  const what = t.folder ? (st.files ? `It and the ${plural(st.files, "file")} in it are deleted.` : "The folder is empty.") : "";
  return `${what}${attached} Everyone in the project loses access. This can't be undone.`.trim();
}
