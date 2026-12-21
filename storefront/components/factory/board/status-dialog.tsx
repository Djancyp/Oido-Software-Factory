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

import type { AgentRole, Status, StatusCategory } from "./model";
import { TAG_COLORS } from "./task-sheet";

// Which agents take tasks from a not-started column (pipeline.md, ADR-P01).
const AGENT_ROLES = {
  "": "No agents",
  refine: "Refining agents: write the spec, then move it to the coding column",
  code: "Coding agents",
};

const CATEGORIES = {
  todo: "Not started",
  active: "Active",
  done: "Done (marks tasks complete)",
};

export type StatusPatch = Pick<Status, "color" | "category" | "wip_limit" | "agent_role">;

type Props = { status: Status | null; onClose: () => void; onSave: (status: Status, patch: StatusPatch) => void };

// Column settings: colour, category and WIP limit. Name stays inline-editable.
export function StatusDialog({ status, onClose, onSave }: Props) {
  return (
    <Dialog open={Boolean(status)} onOpenChange={(o) => !o && onClose()}>
      <DialogContent>{status && <StatusForm key={status.id} status={status} onClose={onClose} onSave={onSave} />}</DialogContent>
    </Dialog>
  );
}

function StatusForm({ status, onClose, onSave }: Props & { status: Status }) {
  const [category, setCategory] = useState<StatusCategory>(status.category);
  const [agentRole, setAgentRole] = useState<AgentRole | "">(status.agent_role ?? "");
  return (
    <form
      className="contents"
      onSubmit={(e) => {
        e.preventDefault();
        const f = new FormData(e.currentTarget);
        const wip = parseInt(String(f.get("wip_limit")), 10);
        onSave(status, {
          color: String(f.get("color")),
          category: String(f.get("category")) as StatusCategory,
          wip_limit: wip > 0 ? wip : null,
          agent_role: category === "todo" && agentRole ? agentRole : null,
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
            onChange={(e) => setCategory(e.currentTarget.value as StatusCategory)}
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
        <Field>
          <FieldLabel htmlFor="status-agent-role">Agents</FieldLabel>
          <NativeSelect
            id="status-agent-role"
            value={category === "todo" ? agentRole : ""}
            disabled={category !== "todo"}
            onChange={(e) => setAgentRole(e.currentTarget.value as AgentRole | "")}
            aria-describedby="status-agent-role-desc"
            className="w-full"
          >
            {Object.entries(AGENT_ROLES).map(([v, l]) => (
              <NativeSelectOption key={v} value={v}>
                {l}
              </NativeSelectOption>
            ))}
          </NativeSelect>
          <FieldDescription id="status-agent-role-desc">
            {category !== "todo"
              ? "Only for “Not started” columns."
              : agentRole === "refine"
                ? "Any task here is handed out once its triage suggestions are reviewed. The refiner's spec goes with it to the coding agent."
                : agentRole === "code"
                  ? "A task is handed out once it's unblocked, has a priority, is marked actionable and has no open triage suggestions."
                  : "Agents don't take tasks from this column."}
          </FieldDescription>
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
