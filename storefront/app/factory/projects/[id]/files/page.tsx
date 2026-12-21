import { notFound, redirect } from "next/navigation";

import { ProjectFiles } from "@/components/factory/files/project-files";
import { Empty, EmptyDescription, EmptyHeader, EmptyTitle } from "@/components/ui/empty";
import { factory } from "@/lib/auth";
import type { FileEntry } from "@/lib/types";

export const metadata = { title: "Project Files | Oido Software Factory" };

// Project files (docs/architecture/files.md); ?prefix=a/b opens a folder.
export default async function FilesPage({ params, searchParams }: PageProps<"/factory/projects/[id]/files">) {
  const [{ id }, sp] = await Promise.all([params, searchParams]);
  const prefix = typeof sp.prefix === "string" ? sp.prefix : "";
  const { status, data } = await factory<{ prefix: string; folders: FileEntry[]; files: FileEntry[] }>(
    `/projects/${encodeURIComponent(id)}/files?prefix=${encodeURIComponent(prefix)}`,
  );
  if (status === 401) redirect("/");
  if (status === 404 || status === 400) notFound();
  if (status === 503) {
    return (
      <Empty className="mx-auto w-full max-w-4xl border">
        <EmptyHeader>
          <EmptyTitle>File storage isn&apos;t set up</EmptyTitle>
          <EmptyDescription>
            This server has no object storage configured. Set S3_ENDPOINT and its keys for the factory to store
            project files.
          </EmptyDescription>
        </EmptyHeader>
      </Empty>
    );
  }
  if (status !== 200) {
    return (
      <Empty className="mx-auto w-full max-w-4xl border">
        <EmptyHeader>
          <EmptyTitle>Files aren&apos;t available</EmptyTitle>
          <EmptyDescription>
            {status === 409
              ? "The folder could not be opened because it conflicts with existing file storage."
              : "The file list could not be loaded. Try again in a moment."}
          </EmptyDescription>
        </EmptyHeader>
      </Empty>
    );
  }
  const list = data!;
  return <ProjectFiles projectId={id} prefix={list.prefix} folders={list.folders} files={list.files} />;
}
