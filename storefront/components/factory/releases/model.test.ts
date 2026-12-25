import assert from "node:assert/strict";
import { test } from "node:test";

import { releaseMarkdown, type Release } from "./model.ts";

const release: Release = {
  id: "r",
  repo: "acme/app",
  sha: "0123456789abcdef",
  previous_sha: null,
  deployed_at: "2026-12-25T10:00:00Z",
  url: "",
  compare_url: null,
  tasks: [
    {
      task_id: "a",
      key: "OSF-1",
      title: "Export",
      prs: [
        { number: 7, title: "OSF-1 export", url: "https://github.com/acme/app/pull/7", merged_by: "octo" },
        { number: 9, title: "OSF-1 fix", url: "https://github.com/acme/app/pull/9", merged_by: "" },
      ],
    },
    { task_id: "b", key: "OSF-2", title: "Import", prs: [] },
  ],
};

test("releaseMarkdown: keys, titles and PR links", () => {
  assert.equal(
    releaseMarkdown(release),
    `## acme/app 0123456 (2026-12-25)

- OSF-1 Export ([#7](https://github.com/acme/app/pull/7), [#9](https://github.com/acme/app/pull/9))
- OSF-2 Import
`,
  );
  assert.match(releaseMarkdown({ ...release, tasks: [] }), /\n\nNo tickets\.\n$/);
});
