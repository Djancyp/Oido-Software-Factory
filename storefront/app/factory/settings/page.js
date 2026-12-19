import { ExternalLinkIcon } from "lucide-react";

import { ThemePicker } from "@/components/factory/theme-picker";
import { Button } from "@/components/ui/button";
import { Item, ItemContent, ItemDescription, ItemGroup, ItemTitle } from "@/components/ui/item";
import { getInstallations, getSettings } from "@/lib/auth";

export const metadata = { title: "Settings | Oido Software Factory" };

export default async function SettingsPage() {
  const [installations, settings] = await Promise.all([getInstallations(), getSettings()]);

  return (
    <div className="mx-auto w-full max-w-4xl">
      <h1 className="text-3xl font-semibold tracking-tight">Settings</h1>

      <section aria-labelledby="appearance-heading" className="mt-10">
        <h2 id="appearance-heading" className="text-lg font-semibold">
          Appearance
        </h2>
        <p className="mt-2 mb-4 text-sm text-muted-foreground">
          Theme for the dashboard, from Omarchy&apos;s palettes. Saved to your account.
        </p>
        <ThemePicker current={settings?.theme ?? "system"} />
      </section>

      <section aria-labelledby="github-heading" className="mt-12">
        <h2 id="github-heading" className="text-lg font-semibold">
          GitHub access
        </h2>
        {installations === null ? (
          <p className="mt-2 text-sm text-muted-foreground">
            Repository access isn&apos;t set up on this server yet (no GitHub App configured).
          </p>
        ) : (
          <>
            <p className="mt-2 text-sm text-muted-foreground">
              {installations.length === 0
                ? "Oido can't see any of your repositories yet."
                : "Accounts where you installed the GitHub App, and how many repositories each grants Oido."}
            </p>
            {installations.length > 0 && (
              <ItemGroup aria-label="GitHub App installations" className="mt-4">
                {installations.map((i) => (
                  <Item key={i.id} role="listitem" variant="outline" size="sm">
                    <ItemContent>
                      <ItemTitle>{i.account_login}</ItemTitle>
                    </ItemContent>
                    <ItemDescription>
                      {i.suspended
                        ? "Suspended"
                        : `${i.repos.length} ${i.repos.length === 1 ? "repository" : "repositories"}`}
                    </ItemDescription>
                  </Item>
                ))}
              </ItemGroup>
            )}
            <Button
              variant={installations.length === 0 ? "default" : "outline"}
              className="mt-4"
              render={<a href="/api/github/install" />}
              nativeButton={false}
            >
              {installations.length === 0 ? "Install the GitHub App" : "Manage access on GitHub"}
              <ExternalLinkIcon data-icon="inline-end" />
            </Button>
          </>
        )}
      </section>
    </div>
  );
}
