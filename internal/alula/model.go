package alula

import "time"

const (
	NotesRef        = "refs/notes/alula-ci"
	Schema          = "https://alula.dev/schemas/ci-result/v1"
	SchemaVersion   = "v1"
	SupportedSchema = "https://alula.dev/schemas/ci-result/v1"
)

type Job struct {
	Name     string `json:"name"`
	Status   string `json:"status"`
	Duration int64  `json:"duration_seconds,omitempty"`
}

type Result struct {
	Schema     string     `json:"schema"`
	Commit     string     `json:"commit"`
	Status     string     `json:"status"`
	Provider   string     `json:"provider,omitempty"`
	RunID      string     `json:"run_id,omitempty"`
	RecordedAt time.Time  `json:"recorded_at"`
	Jobs       []Job      `json:"jobs,omitempty"`
	Artifacts  []string   `json:"artifacts,omitempty"`
	Signature  *Signature `json:"signature,omitempty"`
}

type Signature struct {
	KeyID     string `json:"key_id"`
	Algorithm string `json:"algorithm"`
	Value     string `json:"value"`
}

type Environment struct {
	Name   string `json:"name"`
	Commit string `json:"commit"`
}

type Status struct {
	Commit       string        `json:"commit"`
	Subject      string        `json:"subject"`
	Branch       string        `json:"branch,omitempty"`
	CI           *Result       `json:"ci,omitempty"`
	Environments []Environment `json:"environments,omitempty"`
}
