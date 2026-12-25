package storage

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
)

type Project struct {
	ID                string            `json:"id"`
	Name              string            `json:"name"`
	Root              string            `json:"root"`
	WorkingDirectory  string            `json:"workingDirectory"`
	ContextFiles      map[string]string `json:"contextFiles"`
	EnvironmentRefs   []string          `json:"environmentRefs"`
	DefaultProfileID  string            `json:"defaultProfileId"`
	CommitIdentityID  string            `json:"commitIdentityId,omitempty"`
	WorktreeByDefault bool              `json:"worktreeByDefault,omitempty"`
}

type CommitIdentity struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
}

type Profile struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Agent      string `json:"agent"`
	Executable string `json:"executable"`
	Model      string `json:"model"`
	Effort     string `json:"effort"`
	Permission string `json:"permission"`
	// EditWithoutAsking lets Claude change files without a question. An absent
	// field is off.
	EditWithoutAsking bool `json:"editWithoutAsking,omitempty"`
	// The switches. Each is off when its field is absent.
	ProjectInstructions bool `json:"projectInstructions,omitempty"`
	MCPServers          bool `json:"mcpServers,omitempty"`
	// MCPServerNames limits MCPServers to these servers. Absent means every one.
	MCPServerNames  []string `json:"mcpServerNames,omitempty"`
	Skills          bool     `json:"skills,omitempty"`
	EnvironmentRefs []string `json:"environmentRefs"`
}

type Preferences struct {
	Theme             string `json:"theme"`
	DefaultWorkspace  string `json:"defaultWorkspace"`
	Shell             string `json:"shell"`
	TimeoutSeconds    int    `json:"timeoutSeconds"`
	MaxAttempts       int    `json:"maxAttempts"`
	RetentionDays     int    `json:"retentionDays"`
	MaxConcurrentRuns int    `json:"maxConcurrentRuns"`
	Notifications     bool   `json:"notifications"`
}

func (s *Store) Preferences(ctx context.Context) (Preferences, error) {
	var p Preferences
	err := s.db.QueryRowContext(ctx, `SELECT theme,default_workspace,shell,timeout_seconds,max_attempts,
 retention_days,max_concurrent_runs,notifications FROM settings WHERE id=1`).Scan(&p.Theme, &p.DefaultWorkspace, &p.Shell, &p.TimeoutSeconds, &p.MaxAttempts, &p.RetentionDays, &p.MaxConcurrentRuns, &p.Notifications)
	return p, err
}

func (s *Store) SetPreferences(ctx context.Context, p Preferences) error {
	_, err := s.db.ExecContext(ctx, `UPDATE settings SET theme=?,default_workspace=?,shell=?,timeout_seconds=?,max_attempts=?,
 retention_days=?,max_concurrent_runs=?,notifications=? WHERE id=1`, p.Theme, p.DefaultWorkspace, p.Shell, p.TimeoutSeconds, p.MaxAttempts, p.RetentionDays, p.MaxConcurrentRuns, p.Notifications)
	return err
}

func listConfig[T any](ctx context.Context, db *sql.DB, query string) ([]T, error) {
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []T{}
	for rows.Next() {
		var data string
		var entry T
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(data), &entry); err != nil {
			return nil, err
		}
		result = append(result, entry)
	}
	return result, rows.Err()
}

func (s *Store) Projects(ctx context.Context) ([]Project, error) {
	return listConfig[Project](ctx, s.db, "SELECT config FROM projects ORDER BY rowid")
}

func (s *Store) Profiles(ctx context.Context) ([]Profile, error) {
	return listConfig[Profile](ctx, s.db, "SELECT config FROM agent_profiles ORDER BY name")
}

func (s *Store) Project(ctx context.Context, id string) (Project, error) {
	var data string
	if err := s.db.QueryRowContext(ctx, "SELECT config FROM projects WHERE id=?", id).Scan(&data); err != nil {
		return Project{}, err
	}
	var p Project
	err := json.Unmarshal([]byte(data), &p)
	return p, err
}

// LastRunProject returns the project of the newest run of a workflow. It is
// sql.ErrNoRows without a run, or when that project was removed.
func (s *Store) LastRunProject(ctx context.Context, workflowID string) (Project, error) {
	var data string
	if err := s.db.QueryRowContext(ctx, `SELECT config FROM projects WHERE id=(
 SELECT s.project_id FROM workflow_runs r JOIN run_snapshots s USING(run_id)
 JOIN workflow_versions v ON v.id=s.workflow_version_id
 WHERE v.workflow_id=? ORDER BY r.rowid DESC LIMIT 1)`, workflowID).Scan(&data); err != nil {
		return Project{}, err
	}
	var p Project
	err := json.Unmarshal([]byte(data), &p)
	return p, err
}

func (s *Store) PutProject(ctx context.Context, p Project) (Project, error) {
	query := "UPDATE projects SET root=?,profile_id=nullif(?,''),identity_id=nullif(?,''),config=? WHERE id=?"
	if p.ID == "" {
		p.ID = rand.Text()
		query = "INSERT INTO projects(root,profile_id,identity_id,config,id) VALUES(?,nullif(?,''),nullif(?,''),?,?)"
	}
	data, err := json.Marshal(p)
	if err != nil {
		return Project{}, err
	}
	return p, oneRequest(s.db.ExecContext(ctx, query, p.Root, p.DefaultProfileID, p.CommitIdentityID, string(data), p.ID))
}

func (s *Store) CommitIdentities(ctx context.Context) ([]CommitIdentity, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id,name,email FROM commit_identities ORDER BY name,email")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []CommitIdentity{}
	for rows.Next() {
		var entry CommitIdentity
		if err := rows.Scan(&entry.ID, &entry.Name, &entry.Email); err != nil {
			return nil, err
		}
		result = append(result, entry)
	}
	return result, rows.Err()
}

func (s *Store) PutCommitIdentity(ctx context.Context, id CommitIdentity) (CommitIdentity, error) {
	query := "UPDATE commit_identities SET name=?,email=? WHERE id=?"
	if id.ID == "" {
		id.ID = rand.Text()
		query = "INSERT INTO commit_identities(name,email,id) VALUES(?,?,?)"
	}
	return id, oneRequest(s.db.ExecContext(ctx, query, id.Name, id.Email, id.ID))
}

func (s *Store) RemoveCommitIdentity(ctx context.Context, id string) error {
	return oneRequest(s.db.ExecContext(ctx, "DELETE FROM commit_identities WHERE id=?", id))
}

// CommitIdentityProjects returns the names of projects currently using id.
func (s *Store) CommitIdentityProjects(ctx context.Context, id string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT config FROM projects WHERE identity_id=? ORDER BY rowid", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		var p Project
		if err := json.Unmarshal([]byte(data), &p); err != nil {
			return nil, err
		}
		names = append(names, p.Name)
	}
	return names, rows.Err()
}

func (s *Store) PutProfile(ctx context.Context, p Profile) (Profile, error) {
	query := "UPDATE agent_profiles SET name=?,config=? WHERE id=?"
	if p.ID == "" {
		p.ID = rand.Text()
		query = "INSERT INTO agent_profiles(name,config,id) VALUES(?,?,?)"
	}
	data, err := json.Marshal(p)
	if err != nil {
		return Profile{}, err
	}
	return p, oneRequest(s.db.ExecContext(ctx, query, p.Name, string(data), p.ID))
}

func (s *Store) RemoveProfile(ctx context.Context, id string) error {
	return oneRequest(s.db.ExecContext(ctx, "DELETE FROM agent_profiles WHERE id=?", id))
}

func (s *Store) RemoveProject(ctx context.Context, id string) error {
	return oneRequest(s.db.ExecContext(ctx, "DELETE FROM projects WHERE id=?", id))
}
