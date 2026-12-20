"use client";

import Link from "next/link";
import { usePathname } from "next/navigation";

import {
  SidebarGroup,
  SidebarGroupContent,
  SidebarGroupLabel,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
} from "@/components/ui/sidebar";

import { DOCS_NAV, href } from "./nav";

export function DocsNav() {
  const pathname = usePathname();
  return DOCS_NAV.map((section) => (
    <SidebarGroup key={section.title}>
      <SidebarGroupLabel>{section.title}</SidebarGroupLabel>
      <SidebarGroupContent>
        <SidebarMenu>
          {section.pages.map((p) => {
            const to = href(p.slug);
            const active = pathname === to;
            return (
              <SidebarMenuItem key={p.slug}>
                <SidebarMenuButton
                  isActive={active}
                  render={<Link href={to} aria-current={active ? "page" : undefined} />}
                >
                  <span>{p.title}</span>
                </SidebarMenuButton>
              </SidebarMenuItem>
            );
          })}
        </SidebarMenu>
      </SidebarGroupContent>
    </SidebarGroup>
  ));
}

// Previous / next page at the foot of every docs page.
export function DocsPager() {
  const pathname = usePathname();
  const flat = DOCS_NAV.flatMap((s) => s.pages);
  const i = flat.findIndex((p) => href(p.slug) === pathname);
  if (i < 0) return null;
  const prev = flat[i - 1];
  const next = flat[i + 1];
  return (
    <nav aria-label="Docs pages" className="mt-16 grid grid-cols-2 gap-4 border-t pt-6 text-sm">
      {prev ? (
        <Link href={href(prev.slug)} className="docs-pager rounded-lg border p-4">
          <span className="block text-muted-foreground">Previous</span>
          <span className="font-medium">{prev.title}</span>
        </Link>
      ) : (
        <span />
      )}
      {next && (
        <Link href={href(next.slug)} className="docs-pager rounded-lg border p-4 text-right">
          <span className="block text-muted-foreground">Next</span>
          <span className="font-medium">{next.title}</span>
        </Link>
      )}
    </nav>
  );
}
