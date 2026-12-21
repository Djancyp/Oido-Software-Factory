"use client";

import { ArrowDownIcon, ArrowUpIcon, PlusIcon, XIcon } from "lucide-react";
import { useState } from "react";

import {
  addChecklistItem,
  deleteChecklistItem,
  moveChecklistItem,
  updateChecklistItem,
  type Result,
} from "@/app/factory/projects/[id]/board/actions";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Field, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import type { ChecklistItem } from "@/lib/types";
import { cn } from "cn";

import { stepAfterId } from "./model";

// A task's checklist: add, check off, rename in place, move up/down, delete.
// run() is the sheet's transition wrapper (shows errors, refreshes). Buttons
// use focusableWhenDisabled so a save doesn't drop keyboard focus.
export function TaskChecklist({
  projectId,
  taskId,
  items,
  disabled,
  run,
}: {
  projectId: string;
  taskId: string;
  items: ChecklistItem[];
  disabled: boolean;
  run: (fn: () => Promise<Result | undefined>) => void;
}) {
  const [text, setText] = useState("");
  const ids = items.map((i) => i.id);
  const add = () => {
    const v = text.trim();
    if (!v || disabled) return;
    run(async () => {
      const res = await addChecklistItem(projectId, taskId, v);
      // keep the text on failure, and anything typed while it was saving
      if (!res.error) setText((now) => (now.trim() === v ? "" : now));
      return res;
    });
  };
  const move = (i: number, dir: -1 | 1) => {
    const afterId = stepAfterId(ids, i, dir);
    if (afterId !== undefined) run(() => moveChecklistItem(projectId, taskId, ids[i], afterId));
  };

  return (
    <Field>
      <FieldLabel htmlFor="task-checklist-new">
        Checklist
        {items.length > 0 && (
          <span className="font-normal text-muted-foreground tabular-nums">
            {items.filter((i) => i.done).length}/{items.length}
            <span className="sr-only"> done</span>
          </span>
        )}
      </FieldLabel>
      {items.length > 0 && (
        <ul className="flex flex-col gap-1" aria-label="Checklist items">
          {items.map((it, i) => (
            <li key={it.id} className="flex items-center gap-1">
              <Checkbox
                className="mr-1"
                checked={it.done}
                readOnly={disabled}
                aria-label={`Done: ${it.text}`}
                onCheckedChange={(done) => run(() => updateChecklistItem(projectId, taskId, it.id, { done }))}
              />
              <Input
                key={it.text} // a rename from elsewhere replaces the shown text
                aria-label={`Item ${i + 1} text`}
                defaultValue={it.text}
                maxLength={500}
                className={cn("h-8 min-w-0 flex-1 border-transparent px-1 shadow-none hover:border-input", it.done && "text-muted-foreground line-through")}
                onBlur={(e) => {
                  const v = e.currentTarget.value.trim();
                  if (!v) e.currentTarget.value = it.text;
                  else if (v !== it.text) run(() => updateChecklistItem(projectId, taskId, it.id, { text: v }));
                }}
                onKeyDown={(e) => {
                  if (e.key === "Enter" && !e.nativeEvent.isComposing) e.currentTarget.blur();
                }}
              />
              <Button
                variant="ghost"
                size="icon-xs"
                focusableWhenDisabled
                disabled={disabled || i === 0}
                aria-label={`Move up: ${it.text}`}
                onClick={() => move(i, -1)}
              >
                <ArrowUpIcon />
              </Button>
              <Button
                variant="ghost"
                size="icon-xs"
                focusableWhenDisabled
                disabled={disabled || i === items.length - 1}
                aria-label={`Move down: ${it.text}`}
                onClick={() => move(i, 1)}
              >
                <ArrowDownIcon />
              </Button>
              <Button
                variant="ghost"
                size="icon-xs"
                focusableWhenDisabled
                disabled={disabled}
                aria-label={`Delete item: ${it.text}`}
                onClick={() => run(() => deleteChecklistItem(projectId, taskId, it.id))}
              >
                <XIcon />
              </Button>
            </li>
          ))}
        </ul>
      )}
      <div className="flex gap-2">
        <Input
          id="task-checklist-new"
          placeholder="Add an item, Enter to save"
          maxLength={500}
          value={text}
          onChange={(e) => setText(e.currentTarget.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter" && !e.nativeEvent.isComposing) add();
          }}
        />
        <Button variant="outline" focusableWhenDisabled disabled={disabled || !text.trim()} onClick={add}>
          <PlusIcon data-icon="inline-start" />
          Add
        </Button>
      </div>
    </Field>
  );
}
