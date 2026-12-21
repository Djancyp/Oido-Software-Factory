"use client";

import { useState, type ReactNode } from "react";
import { useFormStatus } from "react-dom";

import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog";
import { Field, FieldDescription, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";

// ConfirmDialog: a button that opens a confirmation before running a form
// action. `trigger` is the opening button's content, `children` the form's
// hidden fields; with `confirmText` the confirm button waits until it's typed.
export function ConfirmDialog({
  trigger,
  title,
  description,
  confirmLabel,
  confirmText,
  action,
  children,
}: {
  trigger: ReactNode;
  title: ReactNode;
  description: ReactNode;
  confirmLabel: string;
  confirmText?: string;
  action: (formData: FormData) => void | Promise<void>;
  children?: ReactNode;
}) {
  const [typed, setTyped] = useState("");
  return (
    <Dialog onOpenChange={(open) => !open && setTyped("")}>
      <DialogTrigger render={<Button variant="destructive" />}>{trigger}</DialogTrigger>
      <DialogContent>
        <form action={action} className="grid gap-4">
          {children}
          <DialogHeader>
            <DialogTitle>{title}</DialogTitle>
            <DialogDescription>{description}</DialogDescription>
          </DialogHeader>
          {confirmText && (
            <Field>
              <FieldLabel htmlFor="confirm-text">
                Type <span className="font-mono">{confirmText}</span> to confirm
              </FieldLabel>
              <Input
                id="confirm-text"
                autoComplete="off"
                spellCheck={false}
                value={typed}
                onChange={(e) => setTyped(e.target.value)}
                aria-describedby="confirm-text-desc"
              />
              <FieldDescription id="confirm-text-desc">This can&apos;t be undone.</FieldDescription>
            </Field>
          )}
          <DialogFooter>
            <DialogClose render={<Button variant="outline" />}>Cancel</DialogClose>
            <Confirm label={confirmLabel} disabled={Boolean(confirmText) && typed !== confirmText} />
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function Confirm({ label, disabled }: { label: string; disabled: boolean }) {
  const { pending } = useFormStatus();
  return (
    <Button type="submit" variant="destructive" disabled={disabled || pending}>
      {pending ? "Working…" : label}
    </Button>
  );
}
