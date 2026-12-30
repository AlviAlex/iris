package manifest

import "time"

// RepresentationState tracks the lifecycle state of a stored representation.
type RepresentationState string

const (
	StatePending    RepresentationState = "pending"
	StateVerifying  RepresentationState = "verifying"
	StateActive     RepresentationState = "active"
	StateSuperseded RepresentationState = "superseded"
	StateRetired    RepresentationState = "retired"
	StateFailed     RepresentationState = "failed"
)

// SidecarRef identifies an immutable side-information object (e.g., Video V1 splice map).
type SidecarRef struct {
	Key    string `json:"key"`
	Role   string `json:"role"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// DictionaryDep identifies an immutable dictionary required to invert a stage.
type DictionaryDep struct {
	ID                string `json:"id"`
	Version           string `json:"version"`
	SHA256            string `json:"sha256"`
	StorageKey        string `json:"storage_key"`
	MinDecoderVersion string `json:"min_decoder_version"`
}

// PipelineStage describes one ordered reversible step (S1..Sn) in a representation pipeline.
// Retrieval executes stages strictly in reverse order (Sn^-1 -> ... -> S1^-1).
type PipelineStage struct {
	StageID              string            `json:"stage_id"`
	Engine               string            `json:"engine"`
	TransformationID     string            `json:"transformation_id"`
	CodecID              string            `json:"codec_id"`
	CodecVersion         string            `json:"codec_version"`
	EncoderSettings      map[string]string `json:"encoder_settings,omitempty"`
	InputFormat          string            `json:"input_format"`
	OutputFormat         string            `json:"output_format"`
	InputSize            int64             `json:"input_size"`
	OutputSize           int64             `json:"output_size"`
	DecoderRequirements  string            `json:"decoder_requirements"`
	SidecarRefs          []SidecarRef      `json:"sidecar_refs,omitempty"`
	DictionaryDeps       []DictionaryDep   `json:"dictionary_deps,omitempty"`
	VersionCompatibility string            `json:"version_compatibility"`
}

// LogicalObject represents a user-uploaded logical file in IRIS.
// Multiple uploads with the same filename can coexist under distinct logical keys.
type LogicalObject struct {
	ID                     string    `json:"id"`
	LogicalKey             string    `json:"logical_key"`
	OriginalFilename       string    `json:"original_filename"`
	ContentType            string    `json:"content_type"`
	DetectedFormat         string    `json:"detected_format"`
	DetectedCategory       string    `json:"detected_category"`
	Generation             int64     `json:"generation"`
	ActiveRepresentationID string    `json:"active_representation_id"`
	CreatedAt              time.Time `json:"created_at"`
	UpdatedAt              time.Time `json:"updated_at"`
}

// Representation describes one physical encoding of a LogicalObject.
type Representation struct {
	ID                  string              `json:"representation_id"`
	LogicalObjectID     string              `json:"logical_object_id"`
	Engine              string              `json:"engine"`
	Codec               string              `json:"codec"`
	CodecVersion        string              `json:"codec_version"`
	EncoderParameters   map[string]string   `json:"encoder_parameters,omitempty"`
	OriginalSize        int64               `json:"original_size"`
	StoredSize          int64               `json:"stored_size"`
	OriginalSHA256      string              `json:"original_sha256"`
	StoredSHA256        string              `json:"stored_sha256"`
	ReconstructedSHA256 string              `json:"reconstructed_sha256"`
	State               RepresentationState `json:"state"`
	PhysicalObjectKey   string              `json:"physical_object_key"`
	ManifestKey         string              `json:"manifest_key,omitempty"`
	CreatedAt           time.Time           `json:"created_at"`
}

// Manifest is an immutable, optionally HMAC-signed metadata record describing a representation's
// ordered transformation pipeline. The SQLite catalog remains authoritative for active status.
type Manifest struct {
	SchemaVersion       string            `json:"schema_version"`
	RepresentationID    string            `json:"representation_id"`
	LogicalObjectID     string            `json:"logical_object_id"`
	LogicalKey          string            `json:"logical_key"`
	OriginalFilename    string            `json:"original_filename"`
	ContentType         string            `json:"content_type"`
	Engine              string            `json:"engine"`
	Codec               string            `json:"codec"`
	CodecVersion        string            `json:"codec_version"`
	EncoderParameters   map[string]string `json:"encoder_parameters,omitempty"`
	OriginalSize        int64             `json:"original_size"`
	StoredSize          int64             `json:"stored_size"`
	OriginalSHA256      string            `json:"original_sha256"`
	StoredSHA256        string            `json:"stored_sha256"`
	ReconstructedSHA256 string            `json:"reconstructed_sha256"`
	PhysicalObjectKey   string            `json:"physical_object_key"`
	Pipeline            []PipelineStage   `json:"pipeline,omitempty"`
	Sidecars            []SidecarRef      `json:"sidecars,omitempty"`
	CreatedAt           time.Time         `json:"created_at"`
	HMACSHA256          string            `json:"hmac_sha256,omitempty"`
}

// ObjectSummary combines a LogicalObject with its currently active Representation.
type ObjectSummary struct {
	LogicalObject        LogicalObject    `json:"logical_object"`
	ActiveRepresentation *Representation  `json:"active_representation"`
	OptimizationJob      *OptimizationJob `json:"optimization_job,omitempty"`
}

// JobState tracks the lifecycle of a background optimization job.
type JobState string

const (
	JobPending   JobState = "pending"
	JobRunning   JobState = "running"
	JobCompleted JobState = "completed"
	JobSkipped   JobState = "skipped"
	JobFailed    JobState = "failed"
	JobCancelled JobState = "cancelled"
)

// OptimizationJob records durable scheduling state, leases, fencing tokens, and controller decisions.
type OptimizationJob struct {
	ID                       string     `json:"job_id"`
	LogicalObjectID          string     `json:"logical_object_id"`
	State                    JobState   `json:"job_state"`
	Priority                 int        `json:"priority"`
	RequestedLevel           string     `json:"requested_level,omitempty"`
	AttemptCount             int        `json:"attempt_count"`
	MaxAttempts              int        `json:"max_attempts"`
	LeaseOwner               string     `json:"lease_owner,omitempty"`
	LeaseExpiry              *time.Time `json:"lease_expiry,omitempty"`
	ExpectedObjectGeneration string     `json:"expected_object_generation,omitempty"`
	ExpectedGeneration       int64      `json:"expected_generation,omitempty"`
	FencingToken             int64      `json:"fencing_token"`
	DecisionJSON             string     `json:"decision_json,omitempty"`
	ErrorDetails             string     `json:"error_details,omitempty"`
	NextRunAt                time.Time  `json:"next_run_at"`
	CreatedAt                time.Time  `json:"created_at"`
	UpdatedAt                time.Time  `json:"updated_at"`
}
