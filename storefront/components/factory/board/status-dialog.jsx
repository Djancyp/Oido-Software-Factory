"use client";

import { useState } from "react";

import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Field, FieldDescription, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { Switch } from "@/components/ui/switch";

import { TAG_COLORS } from "./task-sheet";

const CATEGORIES = {
  todo: "Not started",
  active: "Active",
  done: "Done (marks tasks complete)",
};

// Column settings: colour, category and WIP limit. Name stays inline-editable.
export function StatusDialog({ status, onClose, onSave }) {
  return (
    <Dialog open={Boolean(status)} onOpenChange={(o) => !o && onClose()}>
      <DialogContent>{status && <StatusForm key={status.id} status={status} onClose={onClose} onSave={onSave} />}</DialogContent>
    </Dialog>
  );
}

function StatusForm({ status, onClose, onSave }) {
  const [category, setCategory] = useState(status.category);
  const [agentReady, setAgentReady] = useState(status.agent_ready);
  return (
    <form
      className="contents"
      onSubmit={(e) => {
        e.preventDefault();
        const f = new FormData(e.currentTarget);
        const wip = parseInt(String(f.get("wip_limit")), 10);
        onSave(status, {
          color: String(f.get("color")),
          category: String(f.get("category")),
          wip_limit: wip > 0 ? wip : null,
          agent_ready: category === "todo" && agentReady,
        });
      }}
    >
      <DialogHeader>
        <DialogTitle>“{status.name}” settings</DialogTitle>
        <DialogDescription>Colour, type and work-in-progress limit for this column.</DialogDescription>
      </DialogHeader>
      <FieldGroup>
        <Field>
          <FieldLabel htmlFor="status-color">Colour</FieldLabel>
          <NativeSelect id="status-color" name="color" defaultValue={status.color} className="w-full">
            {[...new Set([status.color, ...TAG_COLORS])].map((c) => (
              <NativeSelectOption key={c} value={c}>
                {c}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        </Field>
        <Field>
          <FieldLabel htmlFor="status-category">Type</FieldLabel>
          <NativeSelect
            id="status-category"
            name="category"
            value={category}
            onChange={(e) => setCategory(e.currentTarget.value)}
            className="w-full"
          >
            {Object.entries(CATEGORIES).map(([v, l]) => (
              <NativeSelectOption key={v} value={v}>
                {l}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        </Field>
        <Field>
          <FieldLabel htmlFor="status-wip">Work-in-progress limit</FieldLabel>
          <Input id="status-wip" name="wip_limit" type="number" min={1} defaultValue={status.wip_limit ?? ""} />
          <FieldDescription>Leave empty for no limit. Over the limit, the column turns red.</FieldDescription>
        </Field>
        <Field orientation="horizontal" className="items-start">
          <Switch
            id="status-agent-ready"
            checked={category === "todo" && agentReady}
            disabled={category !== "todo"}
            onCheckedChange={setAgentReady}
            aria-describedby="status-agent-ready-desc"
          />
          <div className="flex min-w-0 flex-1 flex-col gap-1">
            <FieldLabel htmlFor="status-agent-ready" className="font-normal">
              Agents take tasks from this column
            </FieldLabel>
            <FieldDescription id="status-agent-ready-desc">
              {category === "todo"
                ? "A task is handed out once it's unblocked, has a priority, is marked actionable and has no open triage suggestions."
                : "Only for “Not started” columns."}
            </FieldDescription>
          </div>
        </Field>
      </FieldGroup>
      <DialogFooter>
        <Button type="button" variant="outline" onClick={onClose}>
          Cancel
        </Button>
        <Button type="submit">Save</Button>
      </DialogFooter>
    </form>
  );
}
