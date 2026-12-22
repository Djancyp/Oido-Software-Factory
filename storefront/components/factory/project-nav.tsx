"use client";

import { ActivityIcon, ChevronLeftIcon, FolderIcon, KanbanIcon, LayoutDashboardIcon, SettingsIcon } from "lucide-react";
import Link from "next/link";
import { usePathname } from "next/navigation";
import type { ComponentType, ReactNode } from "react";

import {
  SidebarGroupLabel,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
} from "@/components/ui/sidebar";
import type { Project } from "@/lib/types";

const PROJECT_PAGES = [
  { path: "", label: "Overview", icon: LayoutDashboardIcon },
  { path: "/activity", label: "Project Activity", icon: ActivityIcon },
  { path: "/board", label: "Project Board", icon: KanbanIcon },
  { path: "/files", label: "Project Files", icon: FolderIcon },
  { path: "/settings", label: "Project Settings", icon: SettingsIcon },
];

function NavLink({
  href,
  active,
  icon: Icon,
  children,
}: {
  href: string;
  active: boolean;
  icon: ComponentType;
  children: ReactNode;
}) {
  return (
    <SidebarMenuItem>
      <SidebarMenuButton
        isActive={active}
        render={<Link href={href} aria-current={active ? "page" : undefined} />}
      >
        <Icon />
        <span>{children}</span>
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
            <SidebarMenuButton render={<Link href="/factory" />}>
              <ChevronLeftIcon />
              <span>All projects</span>
            </SidebarMenuButton>
          </SidebarMenuItem>
        </SidebarMenu>
        <SidebarGroupLabel className="mt-2 truncate">{current.name}</SidebarGroupLabel>
        <SidebarMenu className="gap-1">
          {PROJECT_PAGES.map(({ path, label, icon }) => {
            const href = base(current) + path;
            return (
              <NavLink key={label} href={href} active={pathname === href} icon={icon}>
                {label}
              </NavLink>
            );
          })}
        </SidebarMenu>
      </>
    );
  }

  return (
    <>
      <SidebarGroupLabel>{projects.length === 0 ? "No projects yet" : "Your projects"}</SidebarGroupLabel>
      <SidebarMenu className="gap-1">
        {projects.map((p) => (
          <NavLink key={p.id} href={base(p)} active={p === current} icon={FolderIcon}>
            {p.name}
          </NavLink>
        ))}
      </SidebarMenu>
    </>
  );
}
