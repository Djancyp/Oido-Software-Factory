import { FolderPlusIcon } from "lucide-react";

import { NewProjectDialog } from "@/components/factory/new-project-dialog";
import { getInstallations } from "@/lib/auth";
import {
  Empty,
  EmptyContent,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty";

export const metadata = { title: "Projects | Oido Software Factory" };

export default async function Factory() {
  const installations = await getInstallations();
  return (
    <Empty className="flex-1 border">
      <EmptyHeader>
        <EmptyMedia variant="icon">
          <FolderPlusIcon />
        </EmptyMedia>
        <EmptyTitle>Pick or create a project</EmptyTitle>
        <EmptyDescription>
          A project groups the repositories Oido works on together. Choose one from the list, or start a new
          one.
        </EmptyDescription>
      </EmptyHeader>
      <EmptyContent>
        <NewProjectDialog installations={installations} variant="default" />
      </EmptyContent>
    </Empty>
  );
}
