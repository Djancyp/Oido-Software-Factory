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

export type StatusPatch = Pick<Status, "color" | "category" | "wip_limit" | "wip_enforce" | "agent_role" | "on_merge" | "qa" | "deploy_env">;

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
  const [onMerge, setOnMerge] = useState(Boolean(status.on_merge));
  const [qa, setQA] = useState(Boolean(status.qa));
  const [limit, setLimit] = useState(String(status.wip_limit ?? ""));
  const [enforce, setEnforce] = useState(Boolean(status.wip_enforce));
  const wip = parseInt(limit, 10);
  const hasLimit = wip > 0;
  return (
    <form
      className="contents"
      onSubmit={(e) => {
        e.preventDefault();
        const f = new FormData(e.currentTarget);
        onSave(status, {
          color: String(f.get("color")),
          category: String(f.get("category")) as StatusCategory,
          wip_limit: hasLimit ? wip : null,
          wip_enforce: hasLimit && enforce,
          agent_role: category === "todo" && agentRole ? agentRole : null,
          on_merge: category === "active" && onMerge,
          qa: category === "active" && qa,
          deploy_env: category !== "todo" ? String(f.get("deploy_env") ?? "").trim() || null : null,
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
          <Input id="status-wip" type="number" min={1} value={limit} onChange={(e) => setLimit(e.currentTarget.value)} />
          <FieldDescription>Leave empty for no limit. Over the limit, the column turns red.</FieldDescription>
        </Field>
        <Field>
          <div className="flex items-center gap-2">
            <Switch
              id="status-wip-enforce"
              checked={hasLimit && enforce}
              disabled={!hasLimit}
              onCheckedChange={setEnforce}
              aria-describedby="status-wip-enforce-desc"
            />
            <FieldLabel htmlFor="status-wip-enforce" className="font-normal">
              Enforce the limit
            </FieldLabel>
          </div>
          <FieldDescription id="status-wip-enforce-desc">
            {hasLimit
              ? "A full column takes no more tasks from people. If coding agents work in this column or hand tasks back to it, they start nothing new until there is room; work they already hold still lands here."
              : "Set a limit first."}
          </FieldDescription>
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
        <Field>
          <div className="flex items-center gap-2">
            <Switch
              id="status-on-merge"
              checked={category === "active" && onMerge}
              disabled={category !== "active"}
              onCheckedChange={setOnMerge}
              aria-describedby="status-on-merge-desc"
            />
            <FieldLabel htmlFor="status-on-merge" className="font-normal">
              Merged PRs land here
            </FieldLabel>
          </div>
          <FieldDescription id="status-on-merge-desc">
            {category !== "active"
              ? "Only for “Active” columns."
              : "When the project closes issues on deploy or by hand, a merged PR moves its task here instead of to done. One column per project: turning it on here turns it off elsewhere."}
          </FieldDescription>
        </Field>
        <Field>
          <div className="flex items-center gap-2">
            <Switch
              id="status-qa"
              checked={category === "active" && qa}
              disabled={category !== "active"}
              onCheckedChange={setQA}
              aria-describedby="status-qa-desc"
            />
            <FieldLabel htmlFor="status-qa" className="font-normal">
              Tasks that pass QA land here
            </FieldLabel>
          </div>
          <FieldDescription id="status-qa-desc">
            {category !== "active"
              ? "Only for “Active” columns."
              : "Where “QA approve” in the task panel moves a merged task. One column per project; without one it moves to the next active column."}
          </FieldDescription>
        </Field>
        <Field>
          <FieldLabel htmlFor="status-deploy-env">Deploy environment</FieldLabel>
          <Input
            id="status-deploy-env"
            name="deploy_env"
            maxLength={100}
            placeholder="e.g. staging, production"
            defaultValue={status.deploy_env ?? ""}
            disabled={category === "todo"}
            aria-describedby="status-deploy-env-desc"
          />
          <FieldDescription id="status-deploy-env-desc">
            {category === "todo"
              ? "Only for “Active” or “Done” columns."
              : "A successful GitHub deployment to this environment moves the merged tasks it contains here. Empty = none. Each environment maps to one column."}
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
