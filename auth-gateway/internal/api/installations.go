package api

import (
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Djancyp/Oido-Software-Factory/auth-gateway/internal/store"
)

// GitHubApp is the App's server-side identity: it signs JWTs to mint
// installation tokens and verifies webhooks. nil Server.App = repo access off.
type GitHubApp struct {
	ID            string
	Slug          string // github.com/apps/<slug>
	Key           *rsa.PrivateKey
	WebhookSecret []byte
}

// ParseAppKey reads the App private key (GitHub issues PKCS#1; PKCS#8 also accepted).
func ParseAppKey(pemBytes []byte) (*rsa.PrivateKey, error) {
	b, _ := pem.Decode(pemBytes)
	if b == nil {
		return nil, errors.New("no PEM block")
	}
	if k, err := x509.ParsePKCS1PrivateKey(b.Bytes); err == nil {
		return k, nil
	}
	k, err := x509.ParsePKCS8PrivateKey(b.Bytes)
	if err != nil {
		return nil, err
	}
	rk, ok := k.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("not an RSA key")
	}
	return rk, nil
}

// jwt is the App's RS256 bearer for /app/* endpoints (max 10 min life).
func (a *GitHubApp) jwt(now time.Time) (string, error) {
	enc := base64.RawURLEncoding.EncodeToString
	claims, _ := json.Marshal(map[string]any{
		"iat": now.Add(-time.Minute).Unix(), // clock-skew allowance
		"exp": now.Add(9 * time.Minute).Unix(),
		"iss": a.ID,
	})
	unsigned := enc([]byte(`{"alg":"RS256","typ":"JWT"}`)) + "." + enc(claims)
	sum := sha256.Sum256([]byte(unsigned))
	sig, err := rsa.SignPKCS1v15(nil, a.Key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return unsigned + "." + enc(sig), nil
}

// installationToken mints a 1h token for one installation.
// ponytail: minted per use, not cached; factory caches its own (ADR-I02).
func (s *Server) installationToken(ctx context.Context, id int64) (string, error) {
	t, err := s.mintToken(ctx, id, nil)
	return t.Token, err
}

// tokenScope narrows a token (GitHub caps it at the App's permissions and
// the installation's repos); nil = everything the installation granted.
type tokenScope struct {
	RepositoryIDs []int64           `json:"repository_ids,omitempty"`
	Permissions   map[string]string `json:"permissions,omitempty"`
}

type installToken struct {
	Token       string            `json:"token"`
	ExpiresAt   time.Time         `json:"expires_at"`
	Permissions map[string]string `json:"permissions"`
}

func (s *Server) mintToken(ctx context.Context, id int64, scope *tokenScope) (installToken, error) {
	var t installToken
	jwt, err := s.App.jwt(time.Now())
	if err != nil {
		return t, err
	}
	var in any
	if scope != nil {
		in = scope
	}
	err = s.githubDo(ctx, http.MethodPost, jwt, fmt.Sprintf("/app/installations/%d/access_tokens", id), in, &t)
	return t, err
}

type ghInstallation struct {
	ID      int64 `json:"id"`
	Account struct {
		Login string `json:"login"`
		Type  string `json:"type"`
	} `json:"account"`
	SuspendedAt *time.Time `json:"suspended_at"`
}

// ghRepo is GitHub's repo object (the fields we keep) plus its language
// breakdown; it round-trips as JSON into UpsertInstallationRepos.
type ghRepo struct {
	ID          int64            `json:"id"`
	FullName    string           `json:"full_name"`
	Private     bool             `json:"private"`
	Description *string          `json:"description"`
	Stars       int              `json:"stargazers_count"`
	Forks       int              `json:"forks_count"`
	Language    *string          `json:"language"`
	Languages   map[string]int64 `json:"languages"`
}

// fetchInstallation reads one installation and, unless suspended (GitHub
// refuses tokens then), every repo it was granted.
func (s *Server) fetchInstallation(ctx context.Context, inst ghInstallation) (ghInstallation, []ghRepo, error) {
	if inst.Account.Login == "" { // only the id is known (webhook): ask GitHub
		jwt, err := s.App.jwt(time.Now())
		if err != nil {
			return inst, nil, err
		}
		if err := s.githubGet(ctx, jwt, fmt.Sprintf("/app/installations/%d", inst.ID), &inst); err != nil {
			return inst, nil, err
		}
	}
	if inst.SuspendedAt != nil {
		return inst, nil, nil
	}
	tok, err := s.installationToken(ctx, inst.ID)
	if err != nil {
		return inst, nil, err
	}
	var repos []ghRepo
	for page := 1; ; page++ {
		var res struct {
			Repositories []ghRepo `json:"repositories"`
		}
		if err := s.githubGet(ctx, tok, fmt.Sprintf("/installation/repositories?per_page=100&page=%d", page), &res); err != nil {
			return inst, nil, err
		}
		repos = append(repos, res.Repositories...)
		if len(res.Repositories) < 100 {
			break
		}
	}
	return inst, repos, s.fetchLanguages(ctx, tok, repos)
}

// fetchLanguages fills each repo's language breakdown (one call per repo,
// 8 at a time). ponytail: refetched every sync; skip unchanged repos via
// pushed_at if sync latency or rate limits start to matter.
func (s *Server) fetchLanguages(ctx context.Context, tok string, repos []ghRepo) error {
	sem := make(chan struct{}, 8)
	errs := make([]error, len(repos))
	var wg sync.WaitGroup
	for i := range repos {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			errs[i] = s.githubGet(ctx, tok, "/repos/"+repos[i].FullName+"/languages", &repos[i].Languages)
		}()
	}
	wg.Wait()
	return errors.Join(errs...)
}

// saveInstallation upserts the installation and makes installation_repos
// match repos (a suspended one keeps its last known repos).
func saveInstallation(ctx context.Context, q *store.Queries, inst ghInstallation, repos []ghRepo) error {
	susp := pgtype.Timestamptz{}
	if inst.SuspendedAt != nil {
		susp = pgtype.Timestamptz{Time: *inst.SuspendedAt, Valid: true}
	}
	if err := q.UpsertInstallation(ctx, store.UpsertInstallationParams{
		ID: inst.ID, AccountLogin: inst.Account.Login, AccountType: inst.Account.Type, SuspendedAt: susp,
	}); err != nil {
		return err
	}
	if inst.SuspendedAt != nil {
		return nil
	}
	keep := make([]int64, len(repos))
	for i, r := range repos {
		keep[i] = r.ID
	}
	if err := q.PruneInstallationRepos(ctx, store.PruneInstallationReposParams{InstallationID: inst.ID, KeepIds: keep}); err != nil {
		return err
	}
	if repos == nil {
		repos = []ghRepo{} // JSON [] not null
	}
	js, err := json.Marshal(repos)
	if err != nil {
		return err
	}
	return q.UpsertInstallationRepos(ctx, store.UpsertInstallationReposParams{InstallationID: inst.ID, Repos: js})
}

// syncUser rebuilds which installations the user may use, from GitHub's
// answer to *their* token — the only source user_installations is filled from.
func (s *Server) syncUser(ctx context.Context, uid pgtype.UUID, userToken string) error {
	var insts []ghInstallation
	for page := 1; ; page++ {
		var res struct {
			Installations []ghInstallation `json:"installations"`
		}
		if err := s.githubGet(ctx, userToken, fmt.Sprintf("/user/installations?per_page=100&page=%d", page), &res); err != nil {
			return err
		}
		insts = append(insts, res.Installations...)
		if len(res.Installations) < 100 {
			break
		}
	}
	repos := make([][]ghRepo, len(insts))
	for i := range insts {
		var err error
		if insts[i], repos[i], err = s.fetchInstallation(ctx, insts[i]); err != nil {
			return err
		}
	}

	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := store.New(tx)
	if err := q.DeleteUserInstallations(ctx, uid); err != nil {
		return err
	}
	for i, inst := range insts {
		if err := saveInstallation(ctx, q, inst, repos[i]); err != nil {
			return err
		}
		if err := q.AddUserInstallation(ctx, store.AddUserInstallationParams{UserID: uid, InstallationID: inst.ID}); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// syncInstallation refreshes one installation from GitHub (webhook path).
func (s *Server) syncInstallation(ctx context.Context, id int64) error {
	inst, repos, err := s.fetchInstallation(ctx, ghInstallation{ID: id})
	if err != nil {
		return err
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := saveInstallation(ctx, store.New(tx), inst, repos); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Server) githubInstall(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "https://github.com/apps/"+s.App.Slug+"/installations/new", http.StatusFound)
}

// githubSetup is the App's Setup URL (post install/update). Its
// installation_id query is untrusted, so it is ignored: a login round trip
// (instant once authorized) gives a fresh user token and re-syncs.
func (s *Server) githubSetup(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/api/auth/github?next=/factory", http.StatusFound)
}

// githubWebhook keeps installations and their repos in sync. Every handled
// event re-reads the installation from GitHub, so delivery order and
// duplicate deliveries don't matter.
func (s *Server) githubWebhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 5<<20))
	if err != nil {
		http.Error(w, "body too large", http.StatusRequestEntityTooLarge)
		return
	}
	mac := hmac.New(sha256.New, s.App.WebhookSecret)
	mac.Write(body)
	want := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(r.Header.Get("X-Hub-Signature-256")), []byte(want)) {
		// logged: a secret mismatch is otherwise invisible from this side
		slog.Warn("webhook rejected: bad signature", "event", r.Header.Get("X-GitHub-Event"), "delivery", r.Header.Get("X-GitHub-Delivery"))
		http.Error(w, "bad signature", http.StatusUnauthorized)
		return
	}

	var ev struct {
		Action       string `json:"action"`
		Installation struct {
			ID int64 `json:"id"`
		} `json:"installation"`
	}
	if err := json.Unmarshal(body, &ev); err != nil {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	switch event := r.Header.Get("X-GitHub-Event"); {
	case event == "issues", event == "label", event == "pull_request", event == "check_suite", event == "check_run", event == "pull_request_review",
		event == "deployment", event == "deployment_status": // deploy signals (OSF-128)
		err = s.publishEvent(r, event, ev.Action, ev.Installation.ID, body)
		if err != nil {
			// GitHub doesn't redeliver failures by itself; factory's periodic
			// reconcile (ADR-I06) catches what is lost here.
			slog.Error("webhook not queued", "event", event, "delivery", r.Header.Get("X-GitHub-Delivery"), "err", err)
			http.Error(w, "event not queued", http.StatusServiceUnavailable)
			return
		}
	case event == "installation" && ev.Action == "deleted":
		err = s.Q.DeleteInstallation(r.Context(), ev.Installation.ID) // cascades to repos + allocations
	case event == "installation", event == "installation_repositories", event == "installation_target":
		// Re-reading an installation costs a request per repo (languages):
		// ~9 s for 200 repos, past GitHub's 10 s delivery timeout. Answer
		// now, sync after. Idempotent; a sync lost to a crash is redone at
		// the owner's next login (syncUser).
		id := ev.Installation.ID
		s.bg.Go(func() {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Minute)
			defer cancel()
			if err := s.syncInstallation(ctx, id); err != nil {
				slog.Error("installation sync failed", "installation", id, "err", err)
			}
		})
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) myInstallations(w http.ResponseWriter, r *http.Request) {
	uid := userID(r.Context())
	insts, err := s.Q.ListUserInstallations(r.Context(), uid)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	repos, err := s.Q.ListUserInstallationRepos(r.Context(), uid)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	type repo struct {
		ID       int64  `json:"id"`
		FullName string `json:"full_name"`
		Private  bool   `json:"private"`
	}
	byInst := map[int64][]repo{}
	for _, r := range repos {
		byInst[r.InstallationID] = append(byInst[r.InstallationID], repo{r.RepoID, r.FullName, r.Private})
	}
	out := make([]map[string]any, 0, len(insts))
	for _, i := range insts {
		rs := byInst[i.ID]
		if rs == nil {
			rs = []repo{}
		}
		out = append(out, map[string]any{
			"id": i.ID, "account_login": i.AccountLogin, "account_type": i.AccountType,
			"suspended": i.SuspendedAt.Valid, "repos": rs,
		})
	}
	writeJSON(w, out)
}
