package app

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

var ErrReviewRequired = errors.New("review this workflow and project before starting")

// ErrProjectRemoved refuses a request or a stored run whose project is gone.
var ErrProjectRemoved = errors.New("This project was removed from Vela, so nothing can start in it.")

// project loads the project that a request or a stored run names. It is the only
// project that counts; which one is selected does not matter.
func (m *Management) project(ctx context.Context, id string) (storage.Project, error) {
	p, err := m.db.Project(ctx, id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return storage.Project{}, ErrProjectRemoved
	case err != nil:
		return storage.Project{}, errStore
	}
	return p, nil
}

// Show the commands, arguments, inline prompts and project-relative paths
// in Workflow and Project before confirming the digest. Never return the
// contents of arbitrary files named by an imported workflow.
type Review struct {
	Project   storage.Project `json:"project"`
	Workflow  Workflow        `json:"workflow"`
	Workspace string          `json:"workspace"`
	Digest    string          `json:"digest"`
	Trusted   bool            `json:"trusted"`
}

func (m *Management) reviewContext(dir string, files map[string]string) (map[string]workflow.ContextReference, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, errPath
	}
	defer root.Close()
	refs := make(map[string]workflow.ContextReference, len(files))
	for key, path := range files {
		f, err := root.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			return nil, errPath
		}
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			f.Close()
			return nil, errPath
		}
		data, err := io.ReadAll(io.LimitReader(f, workflow.MaxInlineBytes+1))
		f.Close()
		if err != nil || len(data) > workflow.MaxInlineBytes {
			return nil, errPath
		}
		if !utf8.Valid(data) || !m.public(string(data)) {
			return nil, errInvalid
		}
		refs[key] = workflow.ContextReference{Path: path, SHA256: sha256.Sum256(data)}
	}
	return refs, nil
}

func validTimeout(seconds int) bool {
	return seconds >= 0 && int64(seconds) <= math.MaxInt64/int64(time.Second)
}

type prepared struct {
	review     Review
	key        storage.ReviewKey
	frozen     workflow.Frozen
	definition workflow.Definition
}

func (m *Management) prepare(ctx context.Context, projectID, id string, inputs workflow.NonsecretInputs, preview bool) (prepared, error) {
	return m.prepareFrom(ctx, projectID, id, inputs, preview, nil)
}

func (m *Management) prepareFrom(ctx context.Context, projectID, id string, inputs workflow.NonsecretInputs, preview bool, stored *workflow.Definition) (prepared, error) {
	generation, err := m.db.Generation(ctx)
	if err != nil {
		return prepared{}, errStore
	}
	project, err := m.project(ctx, projectID)
	if err != nil {
		return prepared{}, err
	}
	if !m.public(project) {
		return prepared{}, errStore
	}
	dir, err := projectPath(project)
	if err != nil || !m.public(dir) {
		return prepared{}, errPath
	}
	w, err := m.GetWorkflow(ctx, id)
	if err != nil {
		return prepared{}, err
	}
	// Required run values are deliberately outside the review. Freeze reads
	// prompts without substituting inputs. Only execution requires real values.
	if preview {
		inputs = workflow.NonsecretInputs{}
		for name := range w.Definition.Inputs {
			inputs[name] = "preview"
		}
	}
	if !m.public(inputs) {
		return prepared{}, errInvalid
	}
	definition := w.Definition
	if stored != nil {
		definition = *stored
	} else {
		definition, err = workflow.Expand(definition)
		if err != nil {
			return prepared{}, errInvalid
		}
	}
	f, err := workflow.Freeze(definition, dir, inputs)
	if err != nil || f.Workspace != dir {
		return prepared{}, errors.New("check required inputs and workspace prompt files")
	}
	for _, text := range f.Prompts {
		if !m.public(string(text)) {
			return prepared{}, errInvalid
		}
	}
	settings, err := m.Settings(ctx)
	if err != nil || !validTimeout(settings.TimeoutSeconds) {
		return prepared{}, errInvalid
	}
	f.Managed = true
	f.DefaultTimeout = time.Duration(settings.TimeoutSeconds) * time.Second
	f.Context, err = m.reviewContext(dir, project.ContextFiles)
	if err != nil {
		return prepared{}, err
	}
	info, err := os.Stat(dir)
	if err != nil {
		return prepared{}, errPath
	}
	stat := info.Sys().(*syscall.Stat_t)
	digest, err := reviewDigest(generation, project, w, dir, stat.Dev, stat.Ino, f)
	if err != nil {
		return prepared{}, errInvalid
	}
	k := storage.ReviewKey{WorkflowID: w.ID, ProjectID: projectID, VersionID: w.VersionID, Digest: digest, Generation: generation}
	ok, err := m.db.Reviewed(ctx, k)
	if err != nil {
		return prepared{}, errStore
	}
	return prepared{review: Review{Project: project, Workflow: w, Workspace: dir, Digest: digest, Trusted: ok}, key: k, frozen: f, definition: definition}, nil
}

// reviewDigest identifies what a person reviewed. A change to the hashed values
// drops every stored review.
func reviewDigest(generation int64, project storage.Project, w Workflow, dir string, device int32, inode uint64, f workflow.Frozen) (string, error) {
	data, err := json.Marshal([]any{generation, project, w, dir, device, inode, f.Prompts, f.Context, f.DefaultTimeout})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

func (m *Management) ReviewWorkflow(ctx context.Context, projectID, id string) (Review, error) {
	v, err := m.prepare(ctx, projectID, id, nil, true)
	return v.review, err
}

func (m *Management) ConfirmWorkflow(ctx context.Context, projectID, id, versionID, digest string) error {
	v, err := m.prepare(ctx, projectID, id, nil, true)
	if err != nil {
		return err
	}
	if v.key.VersionID != versionID || v.key.Digest != digest {
		return ErrReviewRequired
	}
	return stored(m.db.RecordReview(ctx, v.key))
}

func (m *Management) RevokeWorkflow(ctx context.Context, projectID, versionID string) error {
	return stored(m.db.RevokeReview(ctx, projectID, versionID))
}

// PrepareSnapshot is a backend-only handoff independent of UI selection.
// The caller must hold the project lease. Persist exactly the bytes checked.
func PrepareSnapshot(ctx context.Context, m *Management, runID, projectID, id string, inputs workflow.NonsecretInputs) (storage.RunSnapshot, error) {
	if strings.TrimSpace(runID) == "" || !m.public(runID) {
		return storage.RunSnapshot{}, errInvalid
	}
	v, err := m.prepare(ctx, projectID, id, inputs, false)
	if err != nil {
		return storage.RunSnapshot{}, err
	}
	if !v.review.Trusted {
		return storage.RunSnapshot{}, ErrReviewRequired
	}
	if err = m.db.SaveReviewedSnapshot(ctx, v.key, runID, v.frozen); err != nil {
		return storage.RunSnapshot{}, errStore
	}
	return m.db.LoadRunSnapshot(ctx, runID)
}
