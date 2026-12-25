import { NotificationBell } from "@/components/notifications/notification-bell";
import { SidebarTrigger } from "@/components/ui/sidebar";
import { UserMenu } from "@/components/user-menu";
import type { Me } from "@/lib/auth";

export function AppHeader({ me }: { me: Me }) {
  return (
    <header className="sticky top-0 z-10 flex h-16 shrink-0 items-center justify-between gap-4 border-b bg-background px-4 sm:px-6">
      <div className="flex items-center gap-2">
        <SidebarTrigger aria-label="Toggle projects" className="size-10" />
        <a
          href="/factory"
          className="rounded-sm text-[17px] font-semibold tracking-tight outline-none focus-visible:ring-3 focus-visible:ring-ring/50"
        >
          Oido Software Factory
        </a>
      </div>
      <div className="flex items-center gap-1">
        <NotificationBell />
        <UserMenu me={me} />
      </div>
    </header>
  );
}
