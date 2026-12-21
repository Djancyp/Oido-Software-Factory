import { FolderPlusIcon } from "lucide-react";

import { CreateProjectForm } from "@/components/factory/create-project-form";
import {
  Empty,
  EmptyContent,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty";

export const metadata = { title: "Projects | Oido Software Factory" };

export default function Factory() {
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
        <CreateProjectForm />
      </EmptyContent>
    </Empty>
  );
}
