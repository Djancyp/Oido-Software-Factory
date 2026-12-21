import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { FolderIcon } from "lucide-react";

export default function LoadingFiles() {
  return (
    <Empty className="mx-auto w-full max-w-5xl border" aria-live="polite" aria-busy="true">
      <EmptyHeader>
        <EmptyMedia variant="icon">
          <FolderIcon className="animate-pulse" />
        </EmptyMedia>
        <EmptyTitle>Loading project files…</EmptyTitle>
        <EmptyDescription>Reading folders and files.</EmptyDescription>
      </EmptyHeader>
    </Empty>
  );
}
