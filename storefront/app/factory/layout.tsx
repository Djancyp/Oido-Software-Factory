import { cookies } from "next/headers";
import { redirect } from "next/navigation";

import { AppHeader } from "@/components/app-header";
import { NewProjectDialog } from "@/components/factory/new-project-dialog";
import { ProjectNav } from "@/components/factory/project-nav";
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarGroup,
  SidebarHeader,
  SidebarInset,
  SidebarProvider,
} from "@/components/ui/sidebar";
import { factory, getInstallations, getMe, getSettings } from "@/lib/auth";
import type { Project } from "@/lib/types";
import themes from "@/lib/themes.json";

import "./themes.css";

// Dashboard shell: full-height main area, projects in a sidebar on the left.
export default async function FactoryLayout({ children }: LayoutProps<"/factory">) {
  const [me, { status, data: projects }, settings, jar, installations] = await Promise.all([
    getMe(),
    factory<Project[]>("/projects"),
    getSettings(),
    cookies(),
    getInstallations(),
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
      <Sidebar collapsible="icon">
        <SidebarHeader className="h-16 justify-center border-b px-4">
          <span className="text-sm font-semibold">Projects</span>
        </SidebarHeader>
        <SidebarContent>
          <SidebarGroup>
            <ProjectNav projects={projects ?? []} />
          </SidebarGroup>
        </SidebarContent>
        <SidebarFooter>
          <NewProjectDialog installations={installations} />
        </SidebarFooter>
      </Sidebar>
      <SidebarInset className="min-w-0">
        <AppHeader me={me} />
        <div className="flex flex-1 flex-col p-4 sm:p-6">{children}</div>
      </SidebarInset>
    </SidebarProvider>
  );
}
