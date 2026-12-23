"use client";

import { ArchiveIcon, ArrowRightIcon, FlagIcon, TagIcon, Trash2Icon, XIcon } from "lucide-react";
import { useState, type ReactNode } from "react";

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
import { Button } from "@/components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";

import { PRIORITY, type Priority, type Status, type Tag } from "./model";

const PRIORITIES: Priority[] = ["urgent", "high", "normal", "low", "none"];

// Floating bar for the selected cards. Each choice is one request.
export function BulkBar({
  count,
  statuses,
  tags,
  pending,
  onMove,
  onPriority,
  onTag,
  onArchive,
  canDelete,
  onDelete,
  onClear,
}: {
  count: number;
  statuses: Status[];
  tags: Tag[];
  pending: boolean;
  onMove: (statusId: string) => void;
  onPriority: (priority: Priority) => void;
  onTag: (tagId: string) => void;
  onArchive: () => void;
  canDelete: boolean; // every selected task is archived
  onDelete: () => void;
  onClear: () => void;
}) {
  const [confirming, setConfirming] = useState<"archive" | "delete" | null>(null);
  const del = confirming === "delete";
  const noun = count === 1 ? "task" : "tasks";
  return (
    <div
      role="toolbar"
      aria-label="Bulk actions"
      className="fixed bottom-6 left-1/2 z-40 flex w-max max-w-[calc(100vw-2rem)] -translate-x-1/2 flex-wrap items-center justify-center gap-2 rounded-xl border bg-popover p-2 text-popover-foreground shadow-lg"
    >
      <p role="status" className="px-2 text-sm font-medium tabular-nums">
        {count} selected
      </p>
      <Menu label="Move to" icon={<ArrowRightIcon data-icon="inline-start" />} disabled={pending}>
        {statuses
          .filter((s) => !s.id.startsWith("tmp-"))
          .map((s) => (
            <DropdownMenuItem key={s.id} onClick={() => onMove(s.id)}>
              <span className="size-2 rounded-full" style={{ backgroundColor: s.color }} aria-hidden />
              {s.name}
            </DropdownMenuItem>
          ))}
      </Menu>
      <Menu label="Priority" icon={<FlagIcon data-icon="inline-start" />} disabled={pending}>
        {PRIORITIES.map((p) => (
          <DropdownMenuItem key={p} onClick={() => onPriority(p)}>
            <FlagIcon className={PRIORITY[p]?.className} />
            {PRIORITY[p]?.label ?? "No priority"}
          </DropdownMenuItem>
        ))}
      </Menu>
      <Menu label="Tag" icon={<TagIcon data-icon="inline-start" />} disabled={pending || tags.length === 0}>
        {tags.map((t) => (
          <DropdownMenuItem key={t.id} onClick={() => onTag(t.id)}>
            <span className="size-2 rounded-full" style={{ backgroundColor: t.color }} aria-hidden />
            {t.name}
          </DropdownMenuItem>
        ))}
      </Menu>
      <Button variant="outline" size="sm" disabled={pending} onClick={() => setConfirming("archive")}>
        <ArchiveIcon data-icon="inline-start" />
        Archive
      </Button>
      {canDelete && (
        <Button variant="destructive" size="sm" disabled={pending} onClick={() => setConfirming("delete")}>
          <Trash2Icon data-icon="inline-start" />
          Delete
        </Button>
      )}
      <Button variant="ghost" size="icon-sm" aria-label="Clear selection" onClick={onClear}>
        <XIcon />
      </Button>

      <AlertDialog open={confirming !== null} onOpenChange={(open) => !open && setConfirming(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {del ? "Delete" : "Archive"} {count} {noun}{del && " permanently"}?
            </AlertDialogTitle>
            <AlertDialogDescription>
              {del
                ? "This can't be undone. Linked GitHub issues stay open and are no longer synced."
                : "They leave the board but are kept. “Show archived” in the filter bar brings them back into view."}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction
              variant={del ? "destructive" : "default"}
              onClick={() => {
                setConfirming(null);
                if (del) onDelete();
                else onArchive();
              }}
            >
              {del ? "Delete" : "Archive"}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}

function Menu({ label, icon, disabled, children }: { label: string; icon: ReactNode; disabled: boolean; children: ReactNode }) {
  return (
    <DropdownMenu>
      <DropdownMenuTrigger render={<Button variant="outline" size="sm" />} disabled={disabled}>
        {icon}
        {label}
      </DropdownMenuTrigger>
      <DropdownMenuContent side="top" align="center" className="min-w-44">
        {children}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
