import { PlusIcon } from "lucide-react";
import { cookies } from "next/headers";
import Link from "next/link";
import { redirect } from "next/navigation";

import { AppHeader } from "@/components/app-header";
import { ProjectNav } from "@/components/factory/project-nav";
import { Button } from "@/components/ui/button";
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarGroup,
  SidebarHeader,
  SidebarInset,
  SidebarProvider,
} from "@/components/ui/sidebar";
import { factory, getMe, getSettings } from "@/lib/auth";
import type { Project } from "@/lib/types";
import themes from "@/lib/themes.json";

import "./themes.css";

// Dashboard shell: full-height main area, projects in a sidebar on the left.
export default async function FactoryLayout({ children }: LayoutProps<"/factory">) {
  const [me, { status, data: projects }, settings, jar] = await Promise.all([
    getMe(),
    factory<Project[]>("/projects"),
    getSettings(),
    cookies(),
  ]);
  if (!me || status === 401) redirect("/");
  // Dashboard-only theme: themes.css keys off these attributes; "system"/unknown → default look.
  const theme = themes.find((t) => t.slug === settings?.theme);

  return (
    <SidebarProvider
      defaultOpen={jar.get("sidebar_state")?.value !== "false"}
      data-theme={theme?.slug}
      data-mode={theme?.mode}
    >
      <Sidebar>
        <SidebarHeader className="h-16 justify-center border-b px-4">
          <span className="text-sm font-semibold">Projects</span>
        </SidebarHeader>
        <SidebarContent>
          <SidebarGroup>
            <ProjectNav projects={projects ?? []} />
          </SidebarGroup>
        </SidebarContent>
        <SidebarFooter>
          <Button variant="outline" render={<Link href="/factory" />} nativeButton={false}>
            <PlusIcon data-icon="inline-start" />
            New project
          </Button>
        </SidebarFooter>
      </Sidebar>
      <SidebarInset className="min-w-0">
        <AppHeader me={me} />
        <div className="flex flex-1 flex-col p-4 sm:p-6">{children}</div>
      </SidebarInset>
    </SidebarProvider>
  );
}
