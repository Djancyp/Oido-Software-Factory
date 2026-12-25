// GET /projects/{id}/releases (factory api/releases.go), newest first.
export type Release = {
  id: string;
  repo: string; // owner/name
  sha: string;
  previous_sha: string | null; // the rollback target; null = none known
  deployed_at: string;
  url: string; // the deployed site or its log; "" = none
  compare_url: string | null; // previous_sha...sha on GitHub
  tasks: ReleaseTask[];
};

export type ReleaseTask = { task_id: string; key: string; title: string; prs: ReleasePR[] };
export type ReleasePR = { number: number; title: string; url: string; merged_by: string }; // merged_by: GitHub login, "" = not known

export const shortSha = (sha: string) => sha.slice(0, 7);

// The release as Markdown, for a changelog or an announcement.
export function releaseMarkdown(r: Release): string {
  const lines = r.tasks.map((t) => {
    const prs = t.prs.map((p) => `[#${p.number}](${p.url})`).join(", ");
    return `- ${t.key} ${t.title}${prs && ` (${prs})`}`;
  });
  return [`## ${r.repo} ${shortSha(r.sha)} (${r.deployed_at.slice(0, 10)})`, "", ...(lines.length ? lines : ["No tickets."]), ""].join("\n");
}
