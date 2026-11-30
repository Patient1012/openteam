package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Patient1012/openteam/internal/core"

	// Pure-Go SQLite driver; no CGO is required to run the core.
	_ "modernc.org/sqlite"
)

const timeLayout = time.RFC3339Nano

// SQLite implements Store with a single database file.
type SQLite struct {
	db *sql.DB
}

// OpenSQLite opens (or creates) a database and applies the schema.
func OpenSQLite(path string) (*SQLite, error) {
	if path == "" {
		return nil, errors.New("store: database path is required")
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("store: open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)
	s := &SQLite{db: db}
	if err := s.migrate(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *SQLite) migrate(ctx context.Context) error {
	const schema = `
CREATE TABLE IF NOT EXISTS agent_definitions (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    harness TEXT NOT NULL,
    instructions TEXT NOT NULL DEFAULT '',
    config TEXT NOT NULL DEFAULT '{}',
    created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS agent_instances (
    id TEXT PRIMARY KEY,
    definition_id TEXT NOT NULL,
    harness TEXT NOT NULL,
    state TEXT NOT NULL,
    session_id TEXT NOT NULL DEFAULT '',
    started_at TEXT,
    stopped_at TEXT,
    error TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS sessions (
    id TEXT PRIMARY KEY,
    instance_id TEXT NOT NULL,
    harness TEXT NOT NULL,
    external_ref TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS tasks (
    id TEXT PRIMARY KEY,
    agent_id TEXT NOT NULL,
    parent_id TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL,
    state TEXT NOT NULL,
    result TEXT NOT NULL DEFAULT '',
    error TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sessions_instance ON sessions(instance_id);
CREATE INDEX IF NOT EXISTS idx_tasks_agent ON tasks(agent_id);
CREATE TABLE IF NOT EXISTS messages (
    id TEXT PRIMARY KEY,
    task_id TEXT NOT NULL,
    external_ref TEXT NOT NULL DEFAULT '',
    role TEXT NOT NULL,
    text TEXT NOT NULL,
    tool_name TEXT NOT NULL DEFAULT '',
    tool_input TEXT NOT NULL DEFAULT '',
    tool_output TEXT NOT NULL DEFAULT '',
    streaming INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_messages_task ON messages(task_id);
CREATE INDEX IF NOT EXISTS idx_messages_external_ref ON messages(external_ref);
`
	if _, err := s.db.ExecContext(ctx, schema); err != nil {
		return fmt.Errorf("store: migrate: %w", err)
	}
	if err := s.ensureTaskParentColumn(ctx); err != nil {
		return err
	}
	return nil
}

// ensureTaskParentColumn upgrades databases created before Phase 2.
func (s *SQLite) ensureTaskParentColumn(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `PRAGMA table_info(tasks)`)
	if err != nil {
		return fmt.Errorf("store: inspect tasks table: %w", err)
	}
	defer rows.Close()
	found := false
	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, columnType string
		var defaultValue sql.NullString
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &primaryKey); err != nil {
			return fmt.Errorf("store: scan tasks schema: %w", err)
		}
		if name == "parent_id" {
			found = true
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("store: read tasks schema: %w", err)
	}
	if found {
		return nil
	}
	if _, err := s.db.ExecContext(ctx, `ALTER TABLE tasks ADD COLUMN parent_id TEXT NOT NULL DEFAULT ''`); err != nil {
		return fmt.Errorf("store: migrate parent_id: %w", err)
	}
	return nil
}

// Close closes the underlying database.
func (s *SQLite) Close() error { return s.db.Close() }

func (s *SQLite) SaveAgentDefinition(ctx context.Context, def *core.AgentDefinition) error {
	if def == nil {
		return errors.New("store: nil agent definition")
	}
	config, err := json.Marshal(def.Config)
	if err != nil {
		return fmt.Errorf("store: encode definition config: %w", err)
	}
	_, err = s.db.ExecContext(ctx, `
INSERT INTO agent_definitions (id, name, harness, instructions, config, created_at)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET name=excluded.name, harness=excluded.harness,
    instructions=excluded.instructions, config=excluded.config`,
		string(def.ID), def.Name, def.Harness, def.Instructions, string(config), formatTime(def.CreatedAt))
	if err != nil {
		return fmt.Errorf("store: save definition: %w", err)
	}
	return nil
}

func (s *SQLite) GetAgentDefinition(ctx context.Context, id core.ID) (*core.AgentDefinition, error) {
	var def core.AgentDefinition
	var config string
	var created string
	err := s.db.QueryRowContext(ctx, `
SELECT id, name, harness, instructions, config, created_at
FROM agent_definitions WHERE id = ?`, string(id)).Scan(
		&def.ID, &def.Name, &def.Harness, &def.Instructions, &config, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: get definition: %w", err)
	}
	if err := json.Unmarshal([]byte(config), &def.Config); err != nil {
		return nil, fmt.Errorf("store: decode definition config: %w", err)
	}
	def.CreatedAt = parseTime(created)
	return &def, nil
}

func (s *SQLite) ListAgentDefinitions(ctx context.Context) ([]core.AgentDefinition, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT id, name, harness, instructions, config, created_at FROM agent_definitions ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("store: list definitions: %w", err)
	}
	defer rows.Close()

	defs := make([]core.AgentDefinition, 0)
	for rows.Next() {
		var def core.AgentDefinition
		var config, created string
		if err := rows.Scan(&def.ID, &def.Name, &def.Harness, &def.Instructions, &config, &created); err != nil {
			return nil, fmt.Errorf("store: scan definition: %w", err)
		}
		if err := json.Unmarshal([]byte(config), &def.Config); err != nil {
			return nil, fmt.Errorf("store: decode definition config: %w", err)
		}
		def.CreatedAt = parseTime(created)
		defs = append(defs, def)
	}
	return defs, rows.Err()
}

func (s *SQLite) CreateAgentInstance(ctx context.Context, inst *core.AgentInstance) error {
	if inst == nil {
		return errors.New("store: nil agent instance")
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO agent_instances (id, definition_id, harness, state, session_id, started_at, stopped_at, error)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		string(inst.ID), string(inst.DefinitionID), inst.Harness, string(inst.State),
		string(inst.SessionID), formatTimePtr(inst.StartedAt), formatTimePtr(inst.StoppedAt), inst.Error)
	if err != nil {
		return fmt.Errorf("store: create instance: %w", err)
	}
	return nil
}

func (s *SQLite) UpdateAgentInstance(ctx context.Context, inst *core.AgentInstance) error {
	if inst == nil {
		return errors.New("store: nil agent instance")
	}
	result, err := s.db.ExecContext(ctx, `
UPDATE agent_instances SET definition_id=?, harness=?, state=?, session_id=?,
    started_at=?, stopped_at=?, error=? WHERE id=?`,
		string(inst.DefinitionID), inst.Harness, string(inst.State), string(inst.SessionID),
		formatTimePtr(inst.StartedAt), formatTimePtr(inst.StoppedAt), inst.Error, string(inst.ID))
	if err != nil {
		return fmt.Errorf("store: update instance: %w", err)
	}
	return requireOneRow(result, "update instance")
}

func (s *SQLite) GetAgentInstance(ctx context.Context, id core.ID) (*core.AgentInstance, error) {
	var inst core.AgentInstance
	var started, stopped sql.NullString
	err := s.db.QueryRowContext(ctx, `
SELECT id, definition_id, harness, state, session_id, started_at, stopped_at, error
FROM agent_instances WHERE id = ?`, string(id)).Scan(
		&inst.ID, &inst.DefinitionID, &inst.Harness, &inst.State, &inst.SessionID,
		&started, &stopped, &inst.Error)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: get instance: %w", err)
	}
	inst.StartedAt = parseNullableTime(started)
	inst.StoppedAt = parseNullableTime(stopped)
	return &inst, nil
}

func (s *SQLite) CreateSession(ctx context.Context, sess *core.Session) error {
	if sess == nil {
		return errors.New("store: nil session")
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO sessions (id, instance_id, harness, external_ref, created_at)
VALUES (?, ?, ?, ?, ?)`,
		string(sess.ID), string(sess.InstanceID), sess.Harness, sess.ExternalRef, formatTime(sess.CreatedAt))
	if err != nil {
		return fmt.Errorf("store: create session: %w", err)
	}
	return nil
}

func (s *SQLite) UpdateSession(ctx context.Context, sess *core.Session) error {
	if sess == nil {
		return errors.New("store: nil session")
	}
	result, err := s.db.ExecContext(ctx, `
UPDATE sessions SET instance_id=?, harness=?, external_ref=?, created_at=? WHERE id=?`,
		string(sess.InstanceID), sess.Harness, sess.ExternalRef, formatTime(sess.CreatedAt), string(sess.ID))
	if err != nil {
		return fmt.Errorf("store: update session: %w", err)
	}
	return requireOneRow(result, "update session")
}

func (s *SQLite) GetSession(ctx context.Context, id core.ID) (*core.Session, error) {
	var sess core.Session
	var created string
	err := s.db.QueryRowContext(ctx, `
SELECT id, instance_id, harness, external_ref, created_at FROM sessions WHERE id = ?`, string(id)).
		Scan(&sess.ID, &sess.InstanceID, &sess.Harness, &sess.ExternalRef, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: get session: %w", err)
	}
	sess.CreatedAt = parseTime(created)
	return &sess, nil
}

func (s *SQLite) ListSessions(ctx context.Context, instanceID core.ID) ([]core.Session, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT id, instance_id, harness, external_ref, created_at FROM sessions
WHERE instance_id = ? ORDER BY created_at`, string(instanceID))
	if err != nil {
		return nil, fmt.Errorf("store: list sessions: %w", err)
	}
	defer rows.Close()
	sessions := make([]core.Session, 0)
	for rows.Next() {
		var sess core.Session
		var created string
		if err := rows.Scan(&sess.ID, &sess.InstanceID, &sess.Harness, &sess.ExternalRef, &created); err != nil {
			return nil, fmt.Errorf("store: scan session: %w", err)
		}
		sess.CreatedAt = parseTime(created)
		sessions = append(sessions, sess)
	}
	return sessions, rows.Err()
}

func (s *SQLite) CreateTask(ctx context.Context, task *core.Task) error {
	if task == nil {
		return errors.New("store: nil task")
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO tasks (id, agent_id, parent_id, description, state, result, error, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		string(task.ID), string(task.AgentID), string(task.ParentID), task.Description,
		string(task.State), task.Result, task.Error, formatTime(task.CreatedAt), formatTime(task.UpdatedAt))
	if err != nil {
		return fmt.Errorf("store: create task: %w", err)
	}
	return nil
}

func (s *SQLite) UpdateTask(ctx context.Context, task *core.Task) error {
	if task == nil {
		return errors.New("store: nil task")
	}
	result, err := s.db.ExecContext(ctx, `
UPDATE tasks SET agent_id=?, parent_id=?, description=?, state=?, result=?, error=?, updated_at=? WHERE id=?`,
		string(task.AgentID), string(task.ParentID), task.Description, string(task.State),
		task.Result, task.Error, formatTime(task.UpdatedAt), string(task.ID))
	if err != nil {
		return fmt.Errorf("store: update task: %w", err)
	}
	return requireOneRow(result, "update task")
}

func (s *SQLite) GetTask(ctx context.Context, id core.ID) (*core.Task, error) {
	var task core.Task
	var created, updated string
	err := s.db.QueryRowContext(ctx, `
SELECT id, agent_id, parent_id, description, state, result, error, created_at, updated_at
FROM tasks WHERE id = ?`, string(id)).Scan(
		&task.ID, &task.AgentID, &task.ParentID, &task.Description, &task.State, &task.Result,
		&task.Error, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: get task: %w", err)
	}
	task.CreatedAt = parseTime(created)
	task.UpdatedAt = parseTime(updated)
	return &task, nil
}

func (s *SQLite) ListTasks(ctx context.Context, agentID core.ID) ([]core.Task, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT id, agent_id, parent_id, description, state, result, error, created_at, updated_at
FROM tasks WHERE agent_id = ? ORDER BY created_at`, string(agentID))
	if err != nil {
		return nil, fmt.Errorf("store: list tasks: %w", err)
	}
	return scanTasks(rows)
}

// ListAllTasks returns the most recent tasks across every agent instance. It
// is used by read-only clients such as the TUI; coordination still relies on
// the agent-scoped and queued queries.
func (s *SQLite) ListAllTasks(ctx context.Context) ([]core.Task, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT id, agent_id, parent_id, description, state, result, error, created_at, updated_at
FROM tasks ORDER BY created_at DESC LIMIT 200`)
	if err != nil {
		return nil, fmt.Errorf("store: list all tasks: %w", err)
	}
	return scanTasks(rows)
}

// ListQueuedTasks returns tasks still awaiting execution, including tasks that
// were assigned before a restart.
func (s *SQLite) ListQueuedTasks(ctx context.Context) ([]core.Task, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT id, agent_id, parent_id, description, state, result, error, created_at, updated_at
FROM tasks WHERE state IN (?, ?) ORDER BY created_at`, string(core.TaskPending), string(core.TaskAssigned))
	if err != nil {
		return nil, fmt.Errorf("store: list queued tasks: %w", err)
	}
	return scanTasks(rows)
}

// CreateMessage inserts a new conversation message.
func (s *SQLite) CreateMessage(ctx context.Context, msg *Message) error {
	if msg == nil {
		return errors.New("store: nil message")
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO messages (id, task_id, external_ref, role, text, tool_name, tool_input, tool_output, streaming, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		string(msg.ID), string(msg.TaskID), string(msg.ExternalRef), msg.Role, msg.Text,
		msg.ToolName, msg.ToolInput, msg.ToolOutput, boolToInt(msg.Streaming), formatTime(msg.CreatedAt))
	if err != nil {
		return fmt.Errorf("store: create message: %w", err)
	}
	return nil
}

// UpdateMessage updates an existing conversation message by ID.
func (s *SQLite) UpdateMessage(ctx context.Context, msg *Message) error {
	if msg == nil {
		return errors.New("store: nil message")
	}
	result, err := s.db.ExecContext(ctx, `
UPDATE messages SET role=?, text=?, tool_name=?, tool_input=?, tool_output=?, streaming=?, created_at=? WHERE id=?`,
		msg.Role, msg.Text, msg.ToolName, msg.ToolInput, msg.ToolOutput, boolToInt(msg.Streaming),
		formatTime(msg.CreatedAt), string(msg.ID))
	if err != nil {
		return fmt.Errorf("store: update message: %w", err)
	}
	return requireOneRow(result, "update message")
}

// ListMessages returns all conversation messages for a task, oldest first.
func (s *SQLite) ListMessages(ctx context.Context, taskID core.ID) ([]Message, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT id, task_id, external_ref, role, text, tool_name, tool_input, tool_output, streaming, created_at
FROM messages WHERE task_id = ? ORDER BY created_at`, string(taskID))
	if err != nil {
		return nil, fmt.Errorf("store: list messages: %w", err)
	}
	defer rows.Close()
	var msgs []Message
	for rows.Next() {
		var m Message
		var created string
		var streaming int
		if err := rows.Scan(&m.ID, &m.TaskID, &m.ExternalRef, &m.Role, &m.Text,
			&m.ToolName, &m.ToolInput, &m.ToolOutput, &streaming, &created); err != nil {
			return nil, fmt.Errorf("store: scan message: %w", err)
		}
		m.Streaming = streaming != 0
		m.CreatedAt = parseTime(created)
		msgs = append(msgs, m)
	}
	return msgs, rows.Err()
}

func scanTasks(rows *sql.Rows) ([]core.Task, error) {
	defer rows.Close()
	tasks := make([]core.Task, 0)
	for rows.Next() {
		var task core.Task
		var created, updated string
		if err := rows.Scan(&task.ID, &task.AgentID, &task.ParentID, &task.Description,
			&task.State, &task.Result, &task.Error, &created, &updated); err != nil {
			return nil, fmt.Errorf("store: scan task: %w", err)
		}
		task.CreatedAt = parseTime(created)
		task.UpdatedAt = parseTime(updated)
		tasks = append(tasks, task)
	}
	return tasks, rows.Err()
}

func requireOneRow(result sql.Result, operation string) error {
	count, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: %s: rows affected: %w", operation, err)
	}
	if count == 0 {
		return ErrNotFound
	}
	return nil
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(timeLayout)
}

func formatTimePtr(t *time.Time) any {
	if t == nil {
		return nil
	}
	return formatTime(*t)
}

func parseTime(value string) time.Time {
	if value == "" {
		return time.Time{}
	}
	t, err := time.Parse(timeLayout, value)
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}

func parseNullableTime(value sql.NullString) *time.Time {
	if !value.Valid || value.String == "" {
		return nil
	}
	t := parseTime(value.String)
	return &t
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

var _ Store = (*SQLite)(nil)
