"use client";

import { BotIcon, CheckIcon, CopyIcon, Trash2Icon } from "lucide-react";
import { useState, useTransition } from "react";

import { createAgentToken, revokeAgentToken } from "@/app/factory/projects/[id]/board/actions";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Field, FieldDescription, FieldError, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Item, ItemActions, ItemContent, ItemDescription, ItemGroup, ItemTitle } from "@/components/ui/item";
import type { ActionResult, AgentToken } from "@/lib/types";

const fmt = (t: string | null) => (t ? new Date(t).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" }) : null);

// Agent tokens (docs/architecture/agent-queue.md): create (shown once), list, revoke.
export function AgentTokens({ projectId, tokens, isOwner }: { projectId: string; tokens: AgentToken[]; isOwner: boolean }) {
  const [pending, start] = useTransition();
  const [error, setError] = useState<string | null>(null);
  const [created, setCreated] = useState<{ name: string; token: string } | null>(null);
  const [copied, setCopied] = useState(false);
  const run = (fn: () => Promise<ActionResult>) =>
    start(async () => {
      setError(null);
      const res = await fn();
      if (res?.error) setError(res.error);
    });
  const live = tokens.filter((t) => !t.revoked_at);

  return (
    <FieldGroup>
      <form
        onSubmit={(e) => {
          e.preventDefault();
          const form = e.currentTarget;
          const fd = new FormData(form);
          const name = String(fd.get("name") ?? "").trim();
          const tasksWrite = fd.get("tasks_write") === "on";
          if (!name) return;
          run(async () => {
            const res = await createAgentToken(projectId, name, tasksWrite);
            if (!res.error && res.token) {
              setCreated({ name, token: res.token });
              setCopied(false);
              form.reset();
            }
            return res;
          });
        }}
      >
        <Field data-invalid={error ? true : undefined}>
          <FieldLabel htmlFor="agent-token-name">New agent token</FieldLabel>
          <div className="flex gap-2">
            <Input id="agent-token-name" name="name" maxLength={50} placeholder="Name, e.g. claude-laptop" autoComplete="off" />
            <Button type="submit" disabled={pending}>
              <BotIcon data-icon="inline-start" />
              Create token
            </Button>
          </div>
          <FieldDescription>
            The token is yours: the board shows your name on the tasks its agent takes. It can read and file tickets of this project only, take ready ones, report them done
            or hand them back. It can&apos;t delete anything.
          </FieldDescription>
          <FieldError>{error}</FieldError>
        </Field>
        <Field className="mt-3">
          <div className="flex items-center gap-2">
            <Checkbox id="agent-token-write" name="tasks_write" aria-describedby="agent-token-write-desc" />
            <FieldLabel htmlFor="agent-token-write">Also let it edit tickets</FieldLabel>
          </div>
          <FieldDescription id="agent-token-write-desc">
            Lets the agent change any ticket of this project (title, description, priority, dates, column), except the ones another agent holds. Leave it off unless you need
            it.
          </FieldDescription>
        </Field>
      </form>

      {created && (
        <Field>
          <FieldLabel htmlFor="agent-token-value">Token for “{created.name}”</FieldLabel>
          <div className="flex gap-2">
            <Input id="agent-token-value" readOnly value={created.token} className="font-mono" onFocus={(e) => e.currentTarget.select()} />
            <Button
              type="button"
              variant="outline"
              onClick={() => navigator.clipboard.writeText(created.token).then(() => setCopied(true))}
            >
              {copied ? <CheckIcon data-icon="inline-start" /> : <CopyIcon data-icon="inline-start" />}
              {copied ? "Copied" : "Copy"}
            </Button>
          </div>
          <FieldDescription role="status">
            Copy it now: it won&apos;t be shown again. Agents call{" "}
            <code className="font-mono">POST {typeof window === "undefined" ? "" : window.location.origin}/api/factory/agent/claim</code> with{" "}
            <code className="font-mono">Authorization: Bearer &lt;token&gt;</code>.
          </FieldDescription>
        </Field>
      )}

      {tokens.length > 0 && (
        <ItemGroup aria-label="Agent tokens">
          {tokens.map((t) => (
            <Item key={t.id} role="listitem" variant="outline" size="sm" className={t.revoked_at ? "opacity-60" : undefined}>
              <ItemContent>
                <ItemTitle>
                  {t.name}
                  <span className="font-normal text-muted-foreground">{t.mine ? "(yours)" : `· ${t.user_name}`}</span>
                  {t.tasks_write && <Badge variant="outline">Edits tickets</Badge>}
                </ItemTitle>
                <ItemDescription>
                  {t.revoked_at
                    ? `Revoked ${fmt(t.revoked_at)}`
                    : t.last_used_at
                      ? `Last used ${fmt(t.last_used_at)}`
                      : `Created ${fmt(t.created_at)}, not used yet`}
                </ItemDescription>
              </ItemContent>
              {!t.revoked_at && (t.mine || isOwner) && (
                <ItemActions>
                  <Button
                    variant="ghost"
                    size="sm"
                    disabled={pending}
                    onClick={() => {
                      setCreated(null); // don't keep showing a token that's about to stop working
                      run(() => revokeAgentToken(projectId, t.id));
                    }}
                    aria-label={`Revoke token ${t.name}`}
                  >
                    <Trash2Icon data-icon="inline-start" />
                    Revoke
                  </Button>
                </ItemActions>
              )}
            </Item>
          ))}
        </ItemGroup>
      )}
      {tokens.length > 0 && live.length === 0 && <p className="text-sm text-muted-foreground">All tokens are revoked.</p>}
    </FieldGroup>
  );
}
