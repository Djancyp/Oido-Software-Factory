"use client";

import { ActivityIcon, ChevronLeftIcon, FolderIcon, GaugeIcon, GitBranchIcon, KanbanIcon, LayoutDashboardIcon, RocketIcon, SettingsIcon } from "lucide-react";
import Link from "next/link";
import { usePathname } from "next/navigation";
import type { ComponentType, KeyboardEvent, ReactNode } from "react";

import {
  SidebarGroupLabel,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
} from "@/components/ui/sidebar";
import type { Project } from "@/lib/types";

const PROJECT_PAGES = [
  { path: "", label: "Overview", icon: LayoutDashboardIcon },
  { path: "/activity", label: "Activity", icon: ActivityIcon },
  { path: "/board", label: "Board", icon: KanbanIcon },
  { path: "/work", label: "Work", icon: GitBranchIcon },
  { path: "/releases", label: "Releases", icon: RocketIcon },
  { path: "/insights", label: "Insights", icon: GaugeIcon },
  { path: "/files", label: "Files", icon: FolderIcon },
  { path: "/settings", label: "Settings", icon: SettingsIcon },
];

// 40px targets; a bar on the left marks the current page so it isn't colour alone.
const ITEM =
  "h-10 relative data-active:before:absolute data-active:before:inset-y-2 data-active:before:left-0 data-active:before:w-1 data-active:before:rounded-full data-active:before:bg-sidebar-foreground";

// ArrowUp/Down move focus between links in the same menu.
function arrowNav(e: KeyboardEvent<HTMLElement>) {
  if (e.key !== "ArrowDown" && e.key !== "ArrowUp") return;
  const links = Array.from(e.currentTarget.querySelectorAll<HTMLElement>("a[href]"));
  const i = links.indexOf(document.activeElement as HTMLElement);
  if (i < 0) return;
  e.preventDefault();
  links[(i + (e.key === "ArrowDown" ? 1 : links.length - 1)) % links.length].focus();
}

function NavLink({
  href,
  active,
  icon: Icon,
  label,
}: {
  href: string;
  active: boolean;
  icon: ComponentType;
  label: string;
}) {
  return (
    <SidebarMenuItem>
      <SidebarMenuButton
        isActive={active}
        className={ITEM}
        tooltip={label}
        render={<Link href={href} aria-current={active ? "page" : undefined} />}
      >
        <Icon />
        <span>{label}</span>
      </SidebarMenuButton>
    </SidebarMenuItem>
  );
}

// Drill-down nav: inside a project the sidebar shows that project's pages;
// "All projects" navigates back to /factory, which shows the list again.
export function ProjectNav({ projects }: { projects: Pick<Project, "id" | "name">[] }) {
  const pathname = usePathname();

  const base = (p: { id: string }) => `/factory/projects/${p.id}`;
  const current = projects.find((p) => pathname === base(p) || pathname.startsWith(`${base(p)}/`));

  if (current) {
    return (
      <>
        <SidebarMenu className="gap-1">
          <SidebarMenuItem>
            <SidebarMenuButton className={ITEM} tooltip="All projects" render={<Link href="/factory" />}>
              <ChevronLeftIcon />
              <span>All projects</span>
            </SidebarMenuButton>
          </SidebarMenuItem>
        </SidebarMenu>
        <SidebarGroupLabel className="mt-2 h-10 truncate text-sm font-semibold text-sidebar-foreground" title={current.name}>
          {current.name}
        </SidebarGroupLabel>
        <SidebarMenu className="gap-1" onKeyDown={arrowNav}>
          {PROJECT_PAGES.map(({ path, label, icon }) => {
            const href = base(current) + path;
            return (
              <NavLink key={label} href={href} active={pathname === href} icon={icon} label={label} />
            );
          })}
        </SidebarMenu>
      </>
    );
  }

  return (
    <>
      <SidebarGroupLabel>{projects.length === 0 ? "No projects yet" : "Your projects"}</SidebarGroupLabel>
      <SidebarMenu className="gap-1" onKeyDown={arrowNav}>
        {projects.map((p) => (
          <NavLink key={p.id} href={base(p)} active={false} icon={FolderIcon} label={p.name} />
        ))}
      </SidebarMenu>
    </>
  );
}
