package api

// Release notes (board.md, Releases): what each production deployment
// shipped, and the commit to go back to. Written by the syncer
// (internal/syncer/deploy.go); read-only here, a rollback is a person's call.

import (
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// maxReleases: the newest ones listed. ponytail: no paging until a project
// needs to look further back.
const maxReleases = 100

type releaseJSON struct {
	store.ListReleasesRow
	CompareURL *string       `json:"compare_url"` // previous_sha...sha on GitHub; null = no previous release
	Tasks      []releaseTask `json:"tasks"`
}

type releaseTask struct {
	TaskID pgtype.UUID `json:"task_id"`
	Key    string      `json:"key"`
	Title  string      `json:"title"`
	PRs    []releasePR `json:"prs"`
}

type releasePR struct {
	Number   int32  `json:"number"`
	Title    string `json:"title"`
	URL      string `json:"url"`
	MergedBy string `json:"merged_by"` // GitHub login; "" = not known
}

// getReleases: GET /projects/{id}/releases, newest first, members only (else 404).
func (s *Server) getReleases(w http.ResponseWriter, r *http.Request) {
	pid, ok := pathUUID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	p, err := s.Q.GetProject(ctx, store.GetProjectParams{ID: pid, UserID: userID(ctx)})
	if s.boardErr(w, r, err, "") {
		return
	}
	releases, err := s.Q.ListReleases(ctx, store.ListReleasesParams{ProjectID: pid, Limit: maxReleases})
	if s.boardErr(w, r, err, "") {
		return
	}
	ids := make([]pgtype.UUID, len(releases))
	for i, rel := range releases {
		ids[i] = rel.ID
	}
	tasks, err := s.Q.ListReleaseTasks(ctx, ids)
	if s.boardErr(w, r, err, "") {
		return
	}
	prs, err := s.Q.ListReleasePRs(ctx, ids)
	if s.boardErr(w, r, err, "") {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"releases": buildReleases(p.Key, releases, tasks, prs)})
}

func buildReleases(key string, releases []store.ListReleasesRow, tasks []store.ListReleaseTasksRow, prs []store.ListReleasePRsRow) []releaseJSON {
	byTask := map[pgtype.UUID][]releasePR{} // a task is in one release only
	for _, p := range prs {
		byTask[p.TaskID] = append(byTask[p.TaskID], releasePR{Number: p.Number, Title: p.Title, URL: p.Url, MergedBy: p.MergedBy})
	}
	byRelease := map[pgtype.UUID][]releaseTask{}
	for _, t := range tasks {
		byRelease[t.ReleaseID] = append(byRelease[t.ReleaseID], releaseTask{
			TaskID: t.TaskID, Key: fmt.Sprintf("%s-%d", key, t.Number), Title: t.Title, PRs: orEmpty(byTask[t.TaskID]),
		})
	}
	out := make([]releaseJSON, len(releases))
	for i, rel := range releases {
		out[i] = releaseJSON{ListReleasesRow: rel, Tasks: orEmpty(byRelease[rel.ID])}
		if rel.PreviousSha.Valid {
			out[i].CompareURL = ptr(fmt.Sprintf("https://github.com/%s/compare/%s...%s", rel.Repo, rel.PreviousSha.String, rel.Sha))
		}
	}
	return out
}
