"use client";

import { BellIcon } from "lucide-react";
import { useCallback, useEffect, useRef, useState } from "react";

import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Empty, EmptyDescription, EmptyHeader, EmptyTitle } from "@/components/ui/empty";
import { Item, ItemActions, ItemContent, ItemDescription, ItemGroup, ItemTitle } from "@/components/ui/item";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle, SheetTrigger } from "@/components/ui/sheet";
import { Skeleton } from "@/components/ui/skeleton";

import {
  asPage,
  formatCount,
  hasMore,
  kindLabel,
  mergePage,
  nextCursor,
  notificationHref,
  PAGE_SIZE,
  payloadText,
  type Notification,
} from "./notifications";

const API = "/api/factory/notifications";
const POLL_MS = 60_000;

export function NotificationBell() {
  const [signedOut, setSignedOut] = useState(false);
  const [open, setOpen] = useState(false);
  const [count, setCount] = useState(0);
  const [items, setItems] = useState<Notification[]>([]);
  const [loading, setLoading] = useState(false);
  const [more, setMore] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);
  const reqId = useRef(0);

  const refreshCount = useCallback(async () => {
    try {
      const res = await fetch(`${API}/unread-count`, { cache: "no-store" });
      if (res.status === 401) return setSignedOut(true);
      if (!res.ok) return;
      const body = (await res.json()) as { count?: number };
      setSignedOut(false);
      setCount(typeof body.count === "number" ? body.count : 0);
    } catch {
      // keep the previous count; the next poll retries
    }
  }, []);

  const loadPage = useCallback(async (before: number | null) => {
    const id = ++reqId.current;
    setLoading(true);
    setError(null);
    try {
      const qs = new URLSearchParams({ limit: String(PAGE_SIZE) });
      if (before) qs.set("before", String(before));
      const res = await fetch(`${API}?${qs}`, { cache: "no-store" });
      if (id !== reqId.current) return;
      if (res.status === 401) return setSignedOut(true);
      if (!res.ok) throw new Error(`HTTP ${res.status}`);
      const page = asPage(await res.json());
      setItems((cur) => (before ? mergePage(cur, page) : page));
      setMore(hasMore(page));
    } catch (e) {
      if (id === reqId.current) setError(e instanceof Error ? e.message : "Failed to load");
    } finally {
      if (id === reqId.current) setLoading(false);
    }
  }, []);

  // bounded poll of the count, paused while the tab is hidden
  useEffect(() => {
    const tick = () => {
      if (!document.hidden) void refreshCount();
    };
    tick();
    const t = setInterval(tick, POLL_MS);
    document.addEventListener("visibilitychange", tick);
    return () => {
      clearInterval(t);
      document.removeEventListener("visibilitychange", tick);
    };
  }, [refreshCount]);

  useEffect(() => {
    if (open) {
      setActionError(null);
      void loadPage(null);
      void refreshCount();
    }
  }, [open, loadPage, refreshCount]);

  const markRead = async (n: Notification) => {
    if (n.read_at) return;
    const prev = items;
    const now = new Date().toISOString();
    setItems((cur) => cur.map((x) => (x.id === n.id ? { ...x, read_at: now } : x)));
    setCount((c) => Math.max(0, c - 1));
    setActionError(null);
    try {
      const res = await fetch(`${API}/${n.id}/read`, {
        method: "POST",
        // The "Open" link navigates away right after this fires; keepalive lets
        // the request outlive the page so the notification still ends up read.
        keepalive: true,
      });
      if (!res.ok && res.status !== 404) throw new Error();
    } catch {
      setItems(prev);
      setActionError("Could not mark as read.");
    }
    void refreshCount();
  };

  const markAll = async () => {
    const prev = items;
    const now = new Date().toISOString();
    setItems((cur) => cur.map((x) => (x.read_at ? x : { ...x, read_at: now })));
    setCount(0);
    setActionError(null);
    try {
      const res = await fetch(`${API}/read-all`, { method: "POST" });
      if (!res.ok) throw new Error();
    } catch {
      setItems(prev);
      setActionError("Could not mark all as read.");
    }
    void refreshCount();
  };

  if (signedOut) return null;

  return (
    <Sheet open={open} onOpenChange={setOpen}>
      <SheetTrigger
        render={<Button variant="ghost" size="icon" className="relative size-10" />}
        aria-label={count > 0 ? `Notifications, ${formatCount(count)} unread` : "Notifications"}
      >
        <BellIcon />
        {count > 0 && (
          <Badge className="absolute -top-0.5 -right-0.5 h-4 min-w-4 px-1 text-[10px]">{formatCount(count)}</Badge>
        )}
      </SheetTrigger>
      <SheetContent side="right" className="flex w-full flex-col gap-0 sm:max-w-md">
        <SheetHeader>
          <SheetTitle>Notifications</SheetTitle>
          <SheetDescription>{count > 0 ? `${formatCount(count)} unread` : "You're all caught up."}</SheetDescription>
          <div>
            <Button variant="outline" size="sm" disabled={count === 0} onClick={markAll}>
              Mark all read
            </Button>
          </div>
        </SheetHeader>
        <div className="flex-1 overflow-y-auto px-4 pb-4">
          {actionError && (
            <Alert variant="destructive" className="mb-3">
              <AlertDescription>{actionError}</AlertDescription>
            </Alert>
          )}
          {error && (
            <Alert variant="destructive">
              <AlertTitle>Couldn&apos;t load notifications</AlertTitle>
              <AlertDescription>
                {error}
                <div className="mt-2">
                  <Button variant="outline" size="sm" onClick={() => void loadPage(null)}>
                    Retry
                  </Button>
                </div>
              </AlertDescription>
            </Alert>
          )}
          {!error && loading && items.length === 0 && (
            <div className="flex flex-col gap-2" aria-busy="true">
              {[0, 1, 2].map((i) => (
                <Skeleton key={i} className="h-14 w-full" />
              ))}
            </div>
          )}
          {!error && !loading && items.length === 0 && (
            <Empty>
              <EmptyHeader>
                <EmptyTitle>No notifications</EmptyTitle>
                <EmptyDescription>Project and task activity addressed to you shows up here.</EmptyDescription>
              </EmptyHeader>
            </Empty>
          )}
          {items.length > 0 && (
            <ItemGroup>
              {items.map((n) => {
                const href = notificationHref(n);
                const text = payloadText(n.payload);
                return (
                  <div key={n.id} role="listitem">
                    <Item variant={n.read_at ? "default" : "muted"} size="sm">
                      <ItemContent>
                        <ItemTitle>{kindLabel(n.kind)}</ItemTitle>
                        {text && <ItemDescription>{text}</ItemDescription>}
                      </ItemContent>
                      <ItemActions>
                        {href && (
                          <Button
                            variant="outline"
                            size="xs"
                            nativeButton={false}
                            render={<a href={href} />}
                            onClick={() => void markRead(n)}
                          >
                            Open
                          </Button>
                        )}
                        {!n.read_at && (
                          <Button variant="ghost" size="xs" onClick={() => void markRead(n)}>
                            Mark read
                          </Button>
                        )}
                      </ItemActions>
                    </Item>
                  </div>
                );
              })}
            </ItemGroup>
          )}
          {more && !error && (
            <Button
              variant="outline"
              className="mt-3 w-full"
              disabled={loading}
              onClick={() => void loadPage(nextCursor(items))}
            >
              {loading ? "Loading…" : "Load more"}
            </Button>
          )}
        </div>
      </SheetContent>
    </Sheet>
  );
}
