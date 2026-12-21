"use client";

import { DownloadIcon, ExternalLinkIcon } from "lucide-react";
import { useEffect, useState } from "react";

import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";

export const MAX_UPLOAD = 100 * 2 ** 20; // the factory's cap (files.go)

export type PreviewFile = { name: string; path: string; size?: number };

export const fmtSize = (n: number) =>
  n < 1024 ? `${n} B` : n < 2 ** 20 ? `${(n / 1024).toFixed(1)} KB` : `${(n / 2 ** 20).toFixed(1)} MB`;

// Mirrors previewType in factory/internal/api/files.go: the factory serves
// ?inline=1 with a real type only for these extensions, so anything else
// would arrive as a download anyway.
const KINDS: Record<string, string> = {
  image: "png jpg jpeg gif webp avif",
  video: "mp4 webm",
  audio: "mp3 ogg wav",
  pdf: "pdf",
  text: "txt md log csv json yaml yml toml go js ts py rs sql sh",
};
const BY_EXT: Record<string, string> = Object.fromEntries(Object.entries(KINDS).flatMap(([k, exts]) => exts.split(" ").map((e) => [e, k])));

export function previewKind(name: string) {
  const dot = name.lastIndexOf(".");
  return dot > 0 ? (BY_EXT[name.slice(dot + 1).toLowerCase()] ?? null) : null;
}

export const contentURL = (api: string, path: string, inline?: boolean) =>
  `${api}/files/content?path=${encodeURIComponent(path)}${inline ? "&inline=1" : ""}`;

const TEXT_LIMIT = 2 ** 20;

// The first MiB of a text file, as text: React escapes it, nothing renders.
function TextPreview({ src, size }: { src: string; size?: number }) {
  const [state, setState] = useState<{ text: string | null; error: string | null }>({ text: null, error: null });
  useEffect(() => {
    const ctl = new AbortController();
    fetch(src, {
      headers: { range: `bytes=0-${TEXT_LIMIT - 1}` },
      credentials: "same-origin",
      signal: ctl.signal,
    })
      .then((r) => (r.ok ? r.text() : Promise.reject(new Error(`error ${r.status}`))))
      .then((text) => setState({ text, error: null }))
      .catch((e) => e.name !== "AbortError" && setState({ text: null, error: "Couldn't load the file." }));
    return () => ctl.abort();
  }, [src]);
  if (state.error) return <p className="text-sm text-destructive">{state.error}</p>;
  if (state.text === null) return <p className="text-sm text-muted-foreground">Loading…</p>;
  return (
    <>
      <pre className="max-h-[60vh] overflow-auto rounded-md bg-muted p-3 font-mono text-xs whitespace-pre-wrap">
        {state.text}
      </pre>
      {(size ?? 0) > TEXT_LIMIT && <p className="text-xs text-muted-foreground">Showing the first 1 MB.</p>}
    </>
  );
}

// Preview dialog for one file ({name, path, size}); null = closed.
export function FilePreview({ api, file, onClose }: { api: string; file: PreviewFile | null; onClose: () => void }) {
  const kind = file ? previewKind(file.name) : null;
  const inline = file ? contentURL(api, file.path, true) : undefined;
  return (
    <Dialog open={Boolean(file)} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-3xl">
        <DialogHeader>
          <DialogTitle className="break-all">{file?.name}</DialogTitle>
          <DialogDescription className="break-all">
            {file?.path}
            {file?.size != null && ` · ${fmtSize(file.size)}`}
          </DialogDescription>
        </DialogHeader>
        {kind === "image" && (
          <img src={inline} alt={file!.name} className="mx-auto max-h-[60vh] max-w-full object-contain" />
        )}
        {kind === "video" && <video src={inline} controls className="max-h-[60vh] w-full" />}
        {kind === "audio" && <audio src={inline} controls className="w-full" />}
        {kind === "text" && <TextPreview src={inline!} size={file!.size} />}
        {kind === "pdf" && <p className="text-sm text-muted-foreground">PDFs open in a new tab.</p>}
        <DialogFooter>
          {kind === "pdf" && (
            <Button
              variant="outline"
              render={<a href={inline} target="_blank" rel="noopener noreferrer" />}
              nativeButton={false}
            >
              <ExternalLinkIcon data-icon="inline-start" />
              Open PDF
            </Button>
          )}
          {file && (
            <Button render={<a href={contentURL(api, file.path)} download={file.name} />} nativeButton={false}>
              <DownloadIcon data-icon="inline-start" />
              Download
            </Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
