package app

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/minhntothex/vela/internal/gitrepo"
	"github.com/minhntothex/vela/internal/redact"
	"github.com/minhntothex/vela/internal/storage"
)

const (
	pushTimeout       = 10 * time.Minute
	pushDetailMaxByte = 300
)

var (
	errReviewOutOfDate  = worktreeError{"This review is out of date. Refresh it."}
	errReviewUncertain  = worktreeError{"A step's outcome is unknown and its process may still be writing. Inspect the workspace before reviewing changes."}
	errPublishBusy      = worktreeError{"Another worktree action is already in progress for this worktree."}
	errPublishNoConfirm = worktreeError{"Commit and push confirmation is not available."}
	errIdentityChanged  = worktreeError{"The commit identity changed or is no longer available. Refresh the review."}
	errProjectIDChanged = worktreeError{"The project's commit identity changed. Refresh the review."}
	errRemoteUnknown    = worktreeError{"The chosen remote is not part of this review. Refresh it."}
	errNothingToPush    = worktreeError{"There are no commits beyond the base to push."}
	errLFSNoPush        = worktreeError{"This change has files stored by Git LFS. Push this branch from a terminal so LFS uploads their content."}
	errMultiPushURL     = worktreeError{"This remote has more than one push URL."}
)

// ChangeFileItem describes one changed file in a worktree change review.
type ChangeFileItem struct {
	Path    string `json:"path"`
	OldPath string `json:"oldPath,omitempty"`
	Kind    string `json:"kind"`
	OldMode string `json:"oldMode"`
	NewMode string `json:"newMode"`
	Binary  bool   `json:"binary,omitempty"`
	OldSize int64  `json:"oldSize,omitempty"`
	NewSize int64  `json:"newSize,omitempty"`
	Added   int    `json:"added,omitempty"`
	Removed int    `json:"removed,omitempty"`
}

// ChangeCommitItem describes one commit in a review or unpushed-before-base list.
type ChangeCommitItem struct {
	Hash    string `json:"hash"`
	Subject string `json:"subject"`
	Name    string `json:"name"`
	Email   string `json:"email"`
}

// ChangeIdentityChoice is one selectable commit identity.
type ChangeIdentityChoice struct {
	ID    string `json:"id,omitempty"`
	Name  string `json:"name"`
	Email string `json:"email"`
}

// ChangeIdentity is the identity currently selected for a change review.
type ChangeIdentity struct {
	ID     string `json:"id,omitempty"`
	Name   string `json:"name,omitempty"`
	Email  string `json:"email,omitempty"`
	Source string `json:"source"` // "project", "git", or "none"
}

// ChangeRemote describes one Git remote available to push to.
type ChangeRemote struct {
	Name               string             `json:"name"`
	URL                string             `json:"url"`
	CanPush            bool               `json:"canPush"`
	PushReason         string             `json:"pushReason,omitempty"`
	UnpushedBeforeBase int                `json:"unpushedBeforeBase,omitempty"`
	UnpushedCommits    []ChangeCommitItem `json:"unpushedCommits,omitempty"`
}

// ChangeReview is the complete review prepared for a run's worktree.
type ChangeReview struct {
	Token           string                 `json:"token"`
	RunID           string                 `json:"runId"`
	Base            string                 `json:"base"`
	Parent          string                 `json:"parent"`
	Branch          string                 `json:"branch"`
	Tree            string                 `json:"tree"`
	Unchanged       bool                   `json:"unchanged"`
	Files           []ChangeFileItem       `json:"files"`
	FilesTotal      int                    `json:"filesTotal"`
	FilesHidden     int                    `json:"filesHidden,omitempty"`
	Commits         []ChangeCommitItem     `json:"commits,omitempty"`
	CommitsTotal    int                    `json:"commitsTotal,omitempty"`
	HasLFS          bool                   `json:"hasLfs,omitempty"`
	Identity        ChangeIdentity         `json:"identity"`
	Identities      []ChangeIdentityChoice `json:"identities"`
	GitIdentity     *ChangeIdentityChoice  `json:"gitIdentity,omitempty"`
	Remotes         []ChangeRemote         `json:"remotes"`
	Hooks           []string               `json:"hooks,omitempty"`
	RecordedCommits []storage.RunCommit    `json:"recordedCommits,omitempty"`
	RecordedPushes  []storage.RunPush      `json:"recordedPushes,omitempty"`
}

// CommitChangeRequest asks Vela to commit (and optionally push) a reviewed change.
type CommitChangeRequest struct {
	Token      string `json:"token"`
	Message    string `json:"message"`
	IdentityID string `json:"identityId,omitempty"`
	Remote     string `json:"remote,omitempty"`
}

// CommitChangeResult separates the commit outcome from the optional push outcome.
type CommitChangeResult struct {
	Commit          string `json:"commit"`
	IndexBehind     bool   `json:"indexBehind,omitempty"`
	IndexNotice     string `json:"indexNotice,omitempty"`
	RecordError     string `json:"recordError,omitempty"`
	Pushed          bool   `json:"pushed,omitempty"`
	PushResult      string `json:"pushResult,omitempty"`
	PushFailureKind string `json:"pushFailureKind,omitempty"`
	PushMessage     string `json:"pushMessage,omitempty"`
}

// PushChangeRequest asks Vela to push an already-committed branch tip.
type PushChangeRequest struct {
	Token  string `json:"token"`
	Remote string `json:"remote"`
}

// PushChangeResult reports the outcome of PushChange.
type PushChangeResult struct {
	Commit      string `json:"commit"`
	Branch      string `json:"branch"`
	Remote      string `json:"remote"`
	Pushed      bool   `json:"pushed"`
	Result      string `json:"result"`
	FailureKind string `json:"failureKind,omitempty"`
	Message     string `json:"message,omitempty"`
}

// PublishConfirm carries what the native commit/push confirmation dialog shows.
type PublishConfirm struct {
	PushOnly           bool
	Base               string
	Parent             string
	Tree               string
	Branch             string
	Files              int
	FilesHidden        int // Not listed by the review and not in the line counts.
	Added              int
	Removed            int
	UncommittedFiles   int
	MessageFirstLine   string
	MessageExtraLines  int
	AuthorName         string
	AuthorEmail        string
	Commits            []ChangeCommitItem
	CommitsTotal       int
	Remote             string
	RemoteURL          string
	UnpushedBeforeBase int
}

type storedChangeReview struct {
	token             string
	runID             string
	projectID         string
	snap              storage.RunSnapshot
	worktree          gitrepo.Worktree
	approval          gitrepo.Approval
	review            ChangeReview
	files             map[string]bool
	remotes           map[string]ChangeRemote
	identities        map[string]storage.CommitIdentity
	gitIdentity       *gitrepo.Identity
	projectIdentityID string
}

// AttachPublishConfirm attaches the native confirmation dialog for CommitChange
// and PushChange. Deliberately not a bound method.
func AttachPublishConfirm(r *Runs, fn func(context.Context, PublishConfirm) bool) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.confirmPublish = fn
	r.mu.Unlock()
}

func (r *Runs) getChangeReview(token string) *storedChangeReview {
	if token == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.changeReview == nil || r.changeReview.token != token {
		return nil
	}
	return r.changeReview
}

func (r *Runs) clearChangeReview(token string) {
	r.mu.Lock()
	if r.changeReview != nil && (token == "" || r.changeReview.token == token) {
		r.changeReview = nil
	}
	r.mu.Unlock()
}

func boundDetail(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	end := limit
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end] + "..."
}

// mapGitRepoError maps every gitrepo error kind that can reach the user to one
// fixed English sentence without leaking raw Git stderr.
func mapGitRepoError(err error, secrets []string) error {
	if err == nil {
		return nil
	}
	var ge *gitrepo.Error
	hasGE := errors.As(err, &ge)
	path := ""
	detail := ""
	if hasGE {
		path = redact.Text(ge.Path, secrets...)
		detail = boundDetail(redact.Text(ge.Detail, secrets...), pushDetailMaxByte)
	}
	switch {
	case errors.Is(err, gitrepo.ErrGone):
		return errWorktreeGone
	case errors.Is(err, gitrepo.ErrDetached):
		return worktreeError{"The worktree has a detached HEAD. Switch back to the run's branch first."}
	case errors.Is(err, gitrepo.ErrOtherBranch):
		return worktreeError{"The worktree is on another branch. Switch back to the run's branch first."}
	case errors.Is(err, gitrepo.ErrNoCommit):
		return worktreeError{"The worktree has no commit yet."}
	case errors.Is(err, gitrepo.ErrBusy):
		return worktreeError{"The worktree is in the middle of a merge, rebase or similar Git operation."}
	case errors.Is(err, gitrepo.ErrRewritten):
		return worktreeError{"The base commit is no longer part of the branch."}
	case errors.Is(err, gitrepo.ErrSparse):
		return worktreeError{"Sparse checkout is enabled in this worktree."}
	case errors.Is(err, gitrepo.ErrNested):
		if path != "" {
			return worktreeError{fmt.Sprintf("The worktree contains a nested repository or changed submodule at %s.", path)}
		}
		return worktreeError{"The worktree contains a nested repository or changed submodule."}
	case errors.Is(err, gitrepo.ErrUnreadable):
		if path != "" {
			return worktreeError{fmt.Sprintf("Vela could not read %s while preparing the change.", path)}
		}
		return worktreeError{"Vela could not read a file while preparing the change."}
	case errors.Is(err, gitrepo.ErrSecret):
		if path != "" {
			return worktreeError{fmt.Sprintf("Possible secret found in %s. Remove it before committing.", path)}
		}
		return worktreeError{"Possible secret found in the change. Remove it before committing."}
	case errors.Is(err, gitrepo.ErrNoFile):
		return worktreeError{"That file is not part of this review."}
	case errors.Is(err, gitrepo.ErrMoved):
		return worktreeError{"The worktree changed since this review was prepared. Refresh the review."}
	case errors.Is(err, gitrepo.ErrNothing):
		return worktreeError{"There is nothing to commit."}
	case errors.Is(err, gitrepo.ErrMessage):
		return worktreeError{"Enter a valid UTF-8 commit message without NUL characters."}
	case errors.Is(err, gitrepo.ErrIdentity):
		return worktreeError{"The commit name or email is invalid."}
	case errors.Is(err, gitrepo.ErrIndexBehind):
		return worktreeError{"The commit was made, but the worktree index was not updated."}
	case errors.Is(err, gitrepo.ErrRemoteChanged):
		return worktreeError{"The remote's push address changed since this review was prepared."}
	case errors.Is(err, gitrepo.ErrRemoteMoved):
		return worktreeError{"The remote branch has newer commits. Pull or push from a terminal."}
	case errors.Is(err, gitrepo.ErrSignIn):
		msg := "The remote requires authentication. Push from a terminal or configure credentials."
		if detail != "" {
			msg += " " + detail
		}
		return worktreeError{msg}
	case errors.Is(err, gitrepo.ErrUnreachable):
		return worktreeError{"Could not reach the remote repository."}
	case errors.Is(err, gitrepo.ErrPush):
		msg := "The push was rejected by the remote."
		if detail != "" {
			msg += " " + detail
		}
		return worktreeError{msg}
	case errors.Is(err, gitrepo.ErrTooLarge):
		return worktreeError{"Git output exceeded Vela's size limit."}
	default:
		return worktreeError{"Git could not complete the request."}
	}
}

func classifyPushError(ctx context.Context, err error, secrets []string) (result, failureKind, message string) {
	if err == nil {
		return "pushed", "", ""
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
		return "unknown", "timeout", "The push was cancelled or timed out. It may have arrived on the remote; pushing again is safe."
	}
	msg := mapGitRepoError(err, secrets).Error()
	switch {
	case errors.Is(err, gitrepo.ErrRemoteChanged):
		return "failed", "remote_changed", msg
	case errors.Is(err, gitrepo.ErrRemoteMoved):
		return "failed", "remote_moved", msg
	case errors.Is(err, gitrepo.ErrSignIn):
		return "failed", "sign_in", msg
	case errors.Is(err, gitrepo.ErrUnreachable):
		return "failed", "unreachable", msg
	case errors.Is(err, gitrepo.ErrGone):
		return "failed", "gone", msg
	default:
		return "failed", "push_failed", msg
	}
}

func mapCommits(in []gitrepo.CommitInfo, secrets []string) []ChangeCommitItem {
	if len(in) == 0 {
		return nil
	}
	out := make([]ChangeCommitItem, 0, len(in))
	for _, c := range in {
		out = append(out, ChangeCommitItem{
			Hash:    c.Hash,
			Subject: redact.Text(c.Subject, secrets...),
			Name:    redact.Text(c.Name, secrets...),
			Email:   redact.Text(c.Email, secrets...),
		})
	}
	return out
}

// PrepareChange inspects the run's worktree, writes its change as a tree,
// checks for secrets, LFS, hooks, identities, and remotes, and stores the
// review in memory under a fresh token.
func (r *Runs) PrepareChange(ctx context.Context, runID string) (ChangeReview, error) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return ChangeReview{}, errInvalid
	}
	snap, err := r.m.db.LoadRunSnapshot(ctx, runID)
	if err != nil {
		return ChangeReview{}, mapSafeError(err, errStore)
	}
	wt := snap.Frozen.Worktree
	if wt == nil {
		return ChangeReview{}, errWorktreeNone
	}
	c, err := r.m.db.LoadCheckpoint(ctx, runID)
	if err != nil {
		return ChangeReview{}, mapSafeError(err, errStore)
	}
	if c.Uncertain {
		return ChangeReview{}, errReviewUncertain
	}
	if err := r.checkWorktreeRunsEnded(ctx, runID, wt.Root); err != nil {
		return ChangeReview{}, err
	}
	if err := checkStoredWorktree(ctx, wt); err != nil {
		return ChangeReview{}, err
	}
	detail, err := r.m.db.LoadRunDetail(ctx, runID)
	if err != nil {
		return ChangeReview{}, mapSafeError(err, errStore)
	}

	lease, err := acquireWorktreeLease(snap, "prepare:"+runID)
	if err != nil {
		return ChangeReview{}, mapSafeError(err, errStart)
	}
	defer func() { _ = lease.Release(true) }()

	gitWT := gitWorktree(wt)
	change, err := gitrepo.Prepare(ctx, gitWT, r.m.secrets)
	if err != nil {
		return ChangeReview{}, mapGitRepoError(err, r.m.secrets)
	}

	savedIdentities, err := r.m.db.CommitIdentities(ctx)
	if err != nil {
		return ChangeReview{}, mapSafeError(err, errStore)
	}
	projIdentityID := ""
	if detail.ProjectID != "" {
		if proj, projErr := r.m.project(ctx, detail.ProjectID); projErr == nil {
			projIdentityID = proj.CommitIdentityID
		}
	}
	gitWho, hasGitWho, err := gitrepo.IdentityIn(ctx, wt.Root)
	if err != nil {
		return ChangeReview{}, mapGitRepoError(err, r.m.secrets)
	}

	idMap := make(map[string]storage.CommitIdentity, len(savedIdentities))
	choices := make([]ChangeIdentityChoice, 0, len(savedIdentities))
	for _, id := range savedIdentities {
		idMap[id.ID] = id
		choices = append(choices, ChangeIdentityChoice{ID: id.ID, Name: id.Name, Email: id.Email})
	}
	var gitIDPtr *gitrepo.Identity
	var gitChoice *ChangeIdentityChoice
	if hasGitWho {
		cp := gitWho
		gitIDPtr = &cp
		gitChoice = &ChangeIdentityChoice{Name: gitWho.Name, Email: gitWho.Email}
	}
	selected := ChangeIdentity{Source: "none"}
	if projIdentityID != "" {
		if id, ok := idMap[projIdentityID]; ok {
			selected = ChangeIdentity{ID: id.ID, Name: id.Name, Email: id.Email, Source: "project"}
		}
	}
	if selected.Source == "none" && hasGitWho {
		selected = ChangeIdentity{Name: gitWho.Name, Email: gitWho.Email, Source: "git"}
	}

	rawRemotes, err := gitrepo.Remotes(ctx, wt.Root)
	if err != nil {
		return ChangeReview{}, mapGitRepoError(err, r.m.secrets)
	}
	remotes := make([]ChangeRemote, 0, len(rawRemotes))
	remoteMap := make(map[string]ChangeRemote, len(rawRemotes))
	for _, rem := range rawRemotes {
		unpushed, unpushedTotal, uErr := gitrepo.UnpushedBeforeBase(ctx, gitWT, rem.Name)
		if uErr != nil {
			return ChangeReview{}, mapGitRepoError(uErr, r.m.secrets)
		}
		cr := ChangeRemote{
			Name:               rem.Name,
			URL:                rem.URL,
			CanPush:            true,
			UnpushedBeforeBase: unpushedTotal,
			UnpushedCommits:    mapCommits(unpushed, r.m.secrets),
		}
		if rem.Many {
			cr.CanPush = false
			cr.PushReason = errMultiPushURL.Error()
		} else if change.HasLFS {
			cr.CanPush = false
			cr.PushReason = errLFSNoPush.Error()
		}
		remotes = append(remotes, cr)
		remoteMap[cr.Name] = cr
	}

	hooks, err := gitrepo.ActiveHooks(ctx, gitWT)
	if err != nil {
		return ChangeReview{}, mapGitRepoError(err, r.m.secrets)
	}

	fileItems := make([]ChangeFileItem, 0, len(change.Files))
	fileSet := make(map[string]bool, len(change.Files))
	for _, f := range change.Files {
		fileSet[f.Path] = true
		fileItems = append(fileItems, ChangeFileItem{
			Path:    f.Path,
			OldPath: f.OldPath,
			Kind:    f.Kind,
			OldMode: f.OldMode,
			NewMode: f.NewMode,
			Binary:  f.Binary,
			OldSize: f.OldSize,
			NewSize: f.NewSize,
			Added:   f.Added,
			Removed: f.Removed,
		})
	}

	token := rand.Text()
	review := ChangeReview{
		Token:           token,
		RunID:           runID,
		Base:            change.Base,
		Parent:          change.Parent,
		Branch:          change.Branch,
		Tree:            change.Tree,
		Unchanged:       change.Unchanged,
		Files:           fileItems,
		FilesTotal:      change.FilesTotal,
		FilesHidden:     max(0, change.FilesTotal-len(fileItems)),
		Commits:         mapCommits(change.Commits, r.m.secrets),
		CommitsTotal:    change.CommitsTotal,
		HasLFS:          change.HasLFS,
		Identity:        selected,
		Identities:      choices,
		GitIdentity:     gitChoice,
		Remotes:         remotes,
		Hooks:           hooks,
		RecordedCommits: detail.Commits,
		RecordedPushes:  detail.Pushes,
	}

	stored := &storedChangeReview{
		token:             token,
		runID:             runID,
		projectID:         detail.ProjectID,
		snap:              snap,
		worktree:          gitWT,
		approval:          gitrepo.Approval{Base: change.Base, Parent: change.Parent, Branch: change.Branch, Tree: change.Tree},
		review:            review,
		files:             fileSet,
		remotes:           remoteMap,
		identities:        idMap,
		gitIdentity:       gitIDPtr,
		projectIdentityID: projIdentityID,
	}

	r.mu.Lock()
	if r.closing || ctx.Err() != nil {
		r.mu.Unlock()
		return ChangeReview{}, errStart
	}
	r.changeReview = stored
	r.mu.Unlock()
	return review, nil
}

// ChangeFile returns the redacted diff for one file from the stored review.
func (r *Runs) ChangeFile(ctx context.Context, token, path string) (gitrepo.FileDiff, error) {
	stored := r.getChangeReview(token)
	if stored == nil {
		return gitrepo.FileDiff{}, errReviewOutOfDate
	}
	if !stored.files[path] {
		return gitrepo.FileDiff{}, mapGitRepoError(gitrepo.ErrNoFile, r.m.secrets)
	}
	diff, err := gitrepo.Diff(ctx, stored.worktree, stored.approval.Base, stored.approval.Tree, path)
	if err != nil {
		return gitrepo.FileDiff{}, mapGitRepoError(err, r.m.secrets)
	}
	for i := range diff.Hunks {
		for j := range diff.Hunks[i].Blocks {
			for k, line := range diff.Hunks[i].Blocks[j].Lines {
				diff.Hunks[i].Blocks[j].Lines[k] = redact.Text(line, r.m.secrets...)
			}
		}
	}
	return diff, nil
}

func splitMessageLines(message string) (first string, extra int) {
	trimmed := strings.TrimRight(message, "\r\n")
	lines := strings.Split(trimmed, "\n")
	if len(lines) == 0 {
		return "", 0
	}
	return strings.TrimSuffix(lines[0], "\r"), len(lines) - 1
}

func (r *Runs) resolveCommitIdentity(ctx context.Context, stored *storedChangeReview, identityID string) (gitrepo.Identity, error) {
	// Refuse if the project's chosen identity changed since the review was prepared.
	if stored.projectID != "" {
		if proj, err := r.m.project(ctx, stored.projectID); err == nil {
			if proj.CommitIdentityID != stored.projectIdentityID {
				return gitrepo.Identity{}, errProjectIDChanged
			}
		}
	}
	if identityID != "" {
		reviewed, ok := stored.identities[identityID]
		if !ok {
			return gitrepo.Identity{}, errIdentityChanged
		}
		currentList, err := r.m.db.CommitIdentities(ctx)
		if err != nil {
			return gitrepo.Identity{}, mapSafeError(err, errStore)
		}
		for _, cur := range currentList {
			if cur.ID == identityID {
				if cur.Name != reviewed.Name || cur.Email != reviewed.Email {
					return gitrepo.Identity{}, errIdentityChanged
				}
				return gitrepo.Identity{Name: cur.Name, Email: cur.Email}, nil
			}
		}
		return gitrepo.Identity{}, errIdentityChanged
	}
	if stored.gitIdentity == nil {
		return gitrepo.Identity{}, errIdentityChanged
	}
	who, ok, err := gitrepo.IdentityIn(ctx, stored.worktree.Root)
	if err != nil || !ok || who != *stored.gitIdentity {
		return gitrepo.Identity{}, errIdentityChanged
	}
	return who, nil
}

// CommitChange confirms, commits the reviewed tree, records the commit, and
// optionally pushes it to the chosen remote.
func (r *Runs) CommitChange(ctx context.Context, req CommitChangeRequest) (CommitChangeResult, error) {
	stored := r.getChangeReview(req.Token)
	if stored == nil {
		return CommitChangeResult{}, errReviewOutOfDate
	}
	if stored.review.Unchanged {
		return CommitChangeResult{}, mapGitRepoError(gitrepo.ErrNothing, r.m.secrets)
	}
	if strings.TrimSpace(req.Message) == "" || strings.ContainsRune(req.Message, 0) || !utf8.ValidString(req.Message) {
		return CommitChangeResult{}, mapGitRepoError(gitrepo.ErrMessage, r.m.secrets)
	}
	for _, secret := range r.m.secrets {
		if secret != "" && strings.Contains(req.Message, secret) {
			return CommitChangeResult{}, worktreeError{"Possible secret found in the commit message or identity. Remove it before committing."}
		}
	}
	who, err := r.resolveCommitIdentity(ctx, stored, req.IdentityID)
	if err != nil {
		return CommitChangeResult{}, err
	}
	var pushRemote ChangeRemote
	if req.Remote != "" {
		var ok bool
		pushRemote, ok = stored.remotes[req.Remote]
		if !ok {
			return CommitChangeResult{}, errRemoteUnknown
		}
		if !pushRemote.CanPush {
			return CommitChangeResult{}, worktreeError{pushRemote.PushReason}
		}
	}

	r.mu.Lock()
	confirmFn := r.confirmPublish
	r.mu.Unlock()
	if confirmFn == nil {
		return CommitChangeResult{}, errPublishNoConfirm
	}

	opCtx, endOp, err := r.beginWorktreeOp(ctx, stored.worktree.Root, errPublishBusy)
	if err != nil {
		return CommitChangeResult{}, err
	}
	defer endOp()

	var added, removed int
	for _, f := range stored.review.Files {
		added += f.Added
		removed += f.Removed
	}
	firstLine, extraLines := splitMessageLines(req.Message)
	confirmReq := PublishConfirm{
		Base:               stored.approval.Base,
		Parent:             stored.approval.Parent,
		Tree:               stored.approval.Tree,
		Branch:             stored.approval.Branch,
		Files:              stored.review.FilesTotal,
		FilesHidden:        stored.review.FilesHidden,
		Added:              added,
		Removed:            removed,
		MessageFirstLine:   firstLine,
		MessageExtraLines:  extraLines,
		AuthorName:         who.Name,
		AuthorEmail:        who.Email,
		Commits:            stored.review.Commits,
		CommitsTotal:       stored.review.CommitsTotal,
		Remote:             pushRemote.Name,
		RemoteURL:          pushRemote.URL,
		UnpushedBeforeBase: pushRemote.UnpushedBeforeBase,
	}
	confirmCtx, tooLong := confirmationContext(opCtx)
	if !confirmFn(confirmCtx, confirmReq) {
		if *tooLong {
			return CommitChangeResult{}, errConfirmationTooLong
		}
		if opCtx.Err() != nil {
			return CommitChangeResult{}, errStart
		}
		return CommitChangeResult{}, mapSafeError(errDeclined, errStart)
	}
	if opCtx.Err() != nil {
		return CommitChangeResult{}, errStart
	}

	// Re-check identity right before committing.
	if _, err := r.resolveCommitIdentity(opCtx, stored, req.IdentityID); err != nil {
		return CommitChangeResult{}, err
	}

	lease, err := acquireWorktreeLease(stored.snap, "commit:"+stored.runID)
	if err != nil {
		return CommitChangeResult{}, mapSafeError(err, errStart)
	}
	defer func() { _ = lease.Release(true) }()

	if err := r.checkWorktreeRunsEnded(opCtx, stored.runID, stored.worktree.Root); err != nil {
		return CommitChangeResult{}, err
	}

	commitHash, commitErr := gitrepo.Commit(opCtx, stored.worktree, stored.approval, req.Message, who, r.m.secrets)
	var res CommitChangeResult
	if commitErr != nil {
		if !errors.Is(commitErr, gitrepo.ErrIndexBehind) || commitHash == "" {
			return CommitChangeResult{}, mapGitRepoError(commitErr, r.m.secrets)
		}
		res.IndexBehind = true
		res.IndexNotice = mapGitRepoError(gitrepo.ErrIndexBehind, r.m.secrets).Error()
	}
	res.Commit = commitHash
	r.clearChangeReview(req.Token)

	if _, recErr := r.m.db.RecordRunCommit(context.Background(), stored.runID, storage.RunCommit{
		CommitHash: commitHash,
		ParentHash: stored.approval.Parent,
		TreeHash:   stored.approval.Tree,
		Branch:     stored.approval.Branch,
		Name:       who.Name,
		Email:      who.Email,
		Message:    req.Message,
	}); recErr != nil {
		res.RecordError = "The commit was made, but Vela could not record it in history."
		log.Printf("commit succeeded, but history record could not be saved")
	}

	if pushRemote.Name != "" {
		pushCtx, cancelPush := context.WithTimeout(opCtx, pushTimeout)
		pushErr := gitrepo.Push(pushCtx, stored.worktree, pushRemote.Name, pushRemote.URL, commitHash, stored.approval.Branch)
		result, kind, msg := classifyPushError(pushCtx, pushErr, r.m.secrets)
		cancelPush()
		res.Pushed = result == "pushed"
		res.PushResult = result
		res.PushFailureKind = kind
		res.PushMessage = msg
		if _, recErr := r.m.db.RecordRunPush(context.Background(), stored.runID, storage.RunPush{
			CommitHash:  commitHash,
			Branch:      stored.approval.Branch,
			Remote:      pushRemote.Name,
			URL:         pushRemote.URL,
			Result:      result,
			FailureKind: kind,
		}); recErr != nil {
			log.Printf("push finished, but history record could not be saved")
		}
	}
	return res, nil
}

// PushChange pushes the reviewed branch tip (already committed) to the chosen
// remote after re-running Prepare to recheck credentials, LFS, and tip stability.
func (r *Runs) PushChange(ctx context.Context, req PushChangeRequest) (PushChangeResult, error) {
	stored := r.getChangeReview(req.Token)
	if stored == nil {
		return PushChangeResult{}, errReviewOutOfDate
	}
	if stored.review.CommitsTotal == 0 {
		return PushChangeResult{}, errNothingToPush
	}
	pushRemote, ok := stored.remotes[req.Remote]
	if !ok {
		return PushChangeResult{}, errRemoteUnknown
	}
	if !pushRemote.CanPush {
		return PushChangeResult{}, worktreeError{pushRemote.PushReason}
	}

	r.mu.Lock()
	confirmFn := r.confirmPublish
	r.mu.Unlock()
	if confirmFn == nil {
		return PushChangeResult{}, errPublishNoConfirm
	}

	opCtx, endOp, err := r.beginWorktreeOp(ctx, stored.worktree.Root, errPublishBusy)
	if err != nil {
		return PushChangeResult{}, err
	}
	defer endOp()

	uncommitted := 0
	if !stored.review.Unchanged {
		uncommitted = stored.review.FilesTotal
	}
	confirmReq := PublishConfirm{
		PushOnly:           true,
		Base:               stored.approval.Base,
		Parent:             stored.approval.Parent,
		Branch:             stored.approval.Branch,
		UncommittedFiles:   uncommitted,
		Commits:            stored.review.Commits,
		CommitsTotal:       stored.review.CommitsTotal,
		Remote:             pushRemote.Name,
		RemoteURL:          pushRemote.URL,
		UnpushedBeforeBase: pushRemote.UnpushedBeforeBase,
	}
	confirmCtx, tooLong := confirmationContext(opCtx)
	if !confirmFn(confirmCtx, confirmReq) {
		if *tooLong {
			return PushChangeResult{}, errConfirmationTooLong
		}
		if opCtx.Err() != nil {
			return PushChangeResult{}, errStart
		}
		return PushChangeResult{}, mapSafeError(errDeclined, errStart)
	}
	if opCtx.Err() != nil {
		return PushChangeResult{}, errStart
	}

	lease, err := acquireWorktreeLease(stored.snap, "push:"+stored.runID)
	if err != nil {
		return PushChangeResult{}, mapSafeError(err, errStart)
	}
	defer func() { _ = lease.Release(true) }()

	if err := r.checkWorktreeRunsEnded(opCtx, stored.runID, stored.worktree.Root); err != nil {
		return PushChangeResult{}, err
	}

	fresh, err := gitrepo.Prepare(opCtx, stored.worktree, r.m.secrets)
	if err != nil {
		return PushChangeResult{}, mapGitRepoError(err, r.m.secrets)
	}
	if fresh.Base != stored.approval.Base || fresh.Parent != stored.approval.Parent || fresh.Branch != stored.approval.Branch {
		return PushChangeResult{}, mapGitRepoError(gitrepo.ErrMoved, r.m.secrets)
	}
	if fresh.CommitsTotal == 0 {
		return PushChangeResult{}, errNothingToPush
	}
	if fresh.HasLFS {
		return PushChangeResult{}, errLFSNoPush
	}

	pushCtx, cancelPush := context.WithTimeout(opCtx, pushTimeout)
	pushErr := gitrepo.Push(pushCtx, stored.worktree, pushRemote.Name, pushRemote.URL, stored.approval.Parent, stored.approval.Branch)
	result, kind, msg := classifyPushError(pushCtx, pushErr, r.m.secrets)
	cancelPush()

	if _, recErr := r.m.db.RecordRunPush(context.Background(), stored.runID, storage.RunPush{
		CommitHash:  stored.approval.Parent,
		Branch:      stored.approval.Branch,
		Remote:      pushRemote.Name,
		URL:         pushRemote.URL,
		Result:      result,
		FailureKind: kind,
	}); recErr != nil {
		log.Printf("push finished, but history record could not be saved")
	}

	return PushChangeResult{
		Commit:      stored.approval.Parent,
		Branch:      stored.approval.Branch,
		Remote:      pushRemote.Name,
		Pushed:      result == "pushed",
		Result:      result,
		FailureKind: kind,
		Message:     msg,
	}, nil
}
