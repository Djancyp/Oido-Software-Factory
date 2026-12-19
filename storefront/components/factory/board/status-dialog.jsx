"use client";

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
      <DialogContent>
        {status && (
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
                <NativeSelect id="status-category" name="category" defaultValue={status.category} className="w-full">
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
            </FieldGroup>
            <DialogFooter>
              <Button type="button" variant="outline" onClick={onClose}>
                Cancel
              </Button>
              <Button type="submit">Save</Button>
            </DialogFooter>
          </form>
        )}
      </DialogContent>
    </Dialog>
  );
}
