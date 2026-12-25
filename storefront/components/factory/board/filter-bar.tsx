"use client";

import { ArchiveIcon, FilterIcon, HourglassIcon, SearchIcon, XIcon } from "lucide-react";
import { useEffect, useState } from "react";

import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { InputGroup, InputGroupAddon, InputGroupInput } from "@/components/ui/input-group";
import type { Member } from "@/lib/types";

import { DUE_FILTERS, PRIORITY_LABELS, RELEASE_FILTERS, hasFilters, type Filters, type Tag } from "./model";

const toggle = (arr: string[], v: string, on: boolean) => (on ? [...arr, v] : arr.filter((x) => x !== v)).join(",") || null;

// onChange({ q | priority | tag | assignee | due | release | attention: value|null }) writes the URL.
export type FilterPatch = Partial<Record<"q" | "priority" | "tag" | "assignee" | "due" | "release" | "attention", string | null>>;

export function FilterBar({
  filters,
  tags,
  members = [],
  flagged = 0,
  archived,
  onChange,
  onArchived,
}: {
  filters: Filters;
  tags: Tag[];
  members?: Member[];
  flagged?: number; // tasks the watchdog flagged
  archived: boolean;
  onChange: (patch: FilterPatch) => void;
  onArchived: (on: boolean) => void;
}) {
  const [q, setQ] = useState(filters.q);
  useEffect(() => {
    const t = setTimeout(() => q.trim().toLowerCase() !== filters.q && onChange({ q: q.trim() || null }), 150);
    return () => clearTimeout(t);
  }, [q]); // eslint-disable-line react-hooks/exhaustive-deps

  const active = filters.priority.length + filters.tag.length + filters.assignee.length + (filters.due ? 1 : 0) + (filters.release ? 1 : 0);

  return (
    <div className="flex flex-wrap items-center gap-2" role="search" aria-label="Filter tasks">
      <InputGroup className="w-56">
        <InputGroupAddon>
          <SearchIcon />
        </InputGroupAddon>
        <InputGroupInput
          aria-label="Search tasks"
          placeholder="Search tasks"
          value={q}
          onChange={(e) => setQ(e.currentTarget.value)}
          onKeyDown={(e) => e.key === "Escape" && setQ("")}
        />
      </InputGroup>

      <DropdownMenu>
        <DropdownMenuTrigger render={<Button variant={active ? "secondary" : "outline"} />}>
          <FilterIcon data-icon="inline-start" />
          Filter{active ? ` (${active})` : ""}
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" className="w-56">
          <DropdownMenuGroup>
            <DropdownMenuLabel>Priority</DropdownMenuLabel>
            {Object.entries(PRIORITY_LABELS).map(([v, label]) => (
              <DropdownMenuCheckboxItem
                key={v}
                closeOnClick={false}
                checked={filters.priority.includes(v)}
                onCheckedChange={(on) => onChange({ priority: toggle(filters.priority, v, on) })}
              >
                {label}
              </DropdownMenuCheckboxItem>
            ))}
          </DropdownMenuGroup>
          <DropdownMenuSeparator />
          <DropdownMenuGroup>
            <DropdownMenuLabel>Assignee (any of)</DropdownMenuLabel>
            {[...members.map((m) => ({ id: m.id, name: m.name })), { id: "none", name: "Unassigned" }].map((m) => (
              <DropdownMenuCheckboxItem
                key={m.id}
                closeOnClick={false}
                checked={filters.assignee.includes(m.id)}
                onCheckedChange={(on) => onChange({ assignee: toggle(filters.assignee, m.id, on) })}
              >
                {m.name}
              </DropdownMenuCheckboxItem>
            ))}
          </DropdownMenuGroup>
          <DropdownMenuSeparator />
          <DropdownMenuGroup>
            <DropdownMenuLabel>Due date</DropdownMenuLabel>
            <DropdownMenuRadioGroup value={filters.due} onValueChange={(v) => onChange({ due: v || null })}>
              <DropdownMenuRadioItem value="" closeOnClick={false}>
                Any
              </DropdownMenuRadioItem>
              {Object.entries(DUE_FILTERS).map(([v, label]) => (
                <DropdownMenuRadioItem key={v} value={v} closeOnClick={false}>
                  {label}
                </DropdownMenuRadioItem>
              ))}
            </DropdownMenuRadioGroup>
          </DropdownMenuGroup>
          <DropdownMenuSeparator />
          <DropdownMenuGroup>
            <DropdownMenuLabel>Release</DropdownMenuLabel>
            {Object.entries(RELEASE_FILTERS).map(([v, label]) => (
              <DropdownMenuCheckboxItem
                key={v}
                closeOnClick={false}
                checked={filters.release === v}
                onCheckedChange={(on) => onChange({ release: on ? v : null })}
              >
                {label}
              </DropdownMenuCheckboxItem>
            ))}
          </DropdownMenuGroup>
          {tags.length > 0 && (
            <>
              <DropdownMenuSeparator />
              <DropdownMenuGroup>
                <DropdownMenuLabel>Tags (any of)</DropdownMenuLabel>
                {tags.map((t) => (
                  <DropdownMenuCheckboxItem
                    key={t.id}
                    closeOnClick={false}
                    checked={filters.tag.includes(t.id)}
                    onCheckedChange={(on) => onChange({ tag: toggle(filters.tag, t.id, on) })}
                  >
                    <span className="size-2 rounded-full" style={{ backgroundColor: t.color }} aria-hidden />
                    {t.name}
                  </DropdownMenuCheckboxItem>
                ))}
              </DropdownMenuGroup>
            </>
          )}
        </DropdownMenuContent>
      </DropdownMenu>

      <Button
        variant={filters.attention ? "secondary" : "outline"}
        aria-pressed={filters.attention}
        onClick={() => onChange({ attention: filters.attention ? null : "1" })}
      >
        <HourglassIcon data-icon="inline-start" />
        Needs attention{flagged ? ` (${flagged})` : ""}
      </Button>

      <Button variant={archived ?"secondary" : "outline"} aria-pressed={archived} onClick={() => onArchived(!archived)}>
        <ArchiveIcon data-icon="inline-start" />
        {archived ? "Hide archived" : "Show archived"}
      </Button>

      {hasFilters(filters) && (
        <Button
          variant="ghost"
          onClick={() => {
            setQ("");
            onChange({ q: null, priority: null, tag: null, assignee: null, due: null, release: null, attention: null });
          }}
        >
          <XIcon data-icon="inline-start" />
          Clear
        </Button>
      )}
    </div>
  );
}
