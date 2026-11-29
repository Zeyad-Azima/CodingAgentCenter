// Package model holds the types shared by the agent, the server and the
// dashboard API. Everything here is serialised as JSON.
package model

import "encoding/json"

// Tool identifiers.
const (
	ToolClaudeCode = "claude-code"
	ToolOpenCode   = "opencode"
	ToolCodex      = "codex"
	ToolGemini     = "gemini"
	ToolPi         = "pi"
)

// Tools lists every supported tool, in display order.
var Tools = []string{ToolClaudeCode, ToolOpenCode, ToolCodex, ToolGemini, ToolPi}

// KnownTool reports whether t is one of Tools.
func KnownTool(t string) bool {
	for _, x := range Tools {
		if x == t {
			return true
		}
	}
	return false
}

// ToolInfo describes one coding-agent tool installed on a device.
type ToolInfo struct {
	Name      string `json:"name"`
	Present   bool   `json:"present"`
	Version   string `json:"version,omitempty"`
	DataDir   string `json:"dataDir,omitempty"`
	Running   bool   `json:"running"`
	LastError string `json:"lastError,omitempty"`
}

// SessionMeta is the inventory record for one conversation.
type SessionMeta struct {
	Tool         string `json:"tool"`
	SessionID    string `json:"sessionId"`
	ProjectPath  string `json:"projectPath"`
	Title        string `json:"title,omitempty"`
	MessageCount int    `json:"messageCount"`
	FirstAt      int64  `json:"firstAt"` // unix ms
	LastAt       int64  `json:"lastAt"`  // unix ms
	SizeBytes    int64  `json:"sizeBytes"`
	Fingerprint  string `json:"fingerprint"` // cheap change detector (size+mtime / updated time)
	Live         bool   `json:"live"`
}

// Hello is the first frame an agent sends after connecting.
type Hello struct {
	DeviceID     string     `json:"deviceId"`
	Hostname     string     `json:"hostname"`
	OS           string     `json:"os"`
	Arch         string     `json:"arch"`
	Home         string     `json:"home"`
	AgentVersion string     `json:"agentVersion"`
	Tools        []ToolInfo `json:"tools"`
	// AgentSHA is the SHA-256 of the running agent binary; empty from agents
	// that predate self-update.
	AgentSHA string `json:"agentSha,omitempty"`
	// UpdateBlocked says why this agent can't update itself ("" = it can).
	UpdateBlocked string `json:"updateBlocked,omitempty"`
}

// UpdateRequest asks an agent to replace itself with the server's build.
// The hash arrives over the authenticated WebSocket, so the download itself
// can be plain HTTP.
type UpdateRequest struct {
	Path   string `json:"path"` // /downloads/cac-agent-<os>-<arch>
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// UpdateResult is the agent's answer; when Restarting is set it re-executes
// itself right after replying.
type UpdateResult struct {
	Restarting bool   `json:"restarting"`
	Current    bool   `json:"current"` // already running that build
	From       string `json:"from"`
}

// Inventory is sent periodically and whenever local sessions change.
type Inventory struct {
	Tools    []ToolInfo    `json:"tools"`
	Sessions []SessionMeta `json:"sessions"`
}

// Envelope is the single frame type on the agent WebSocket.
//
//	agent -> server: hello, inventory, response, log
//	server -> agent: request, ping
type Envelope struct {
	Type    string          `json:"type"`
	ID      string          `json:"id,omitempty"`
	Op      string          `json:"op,omitempty"`
	Error   string          `json:"error,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// Agent operations (Envelope.Op on type=request).
const (
	OpExport    = "export"
	OpImport    = "import"
	OpInventory = "inventory"
	OpDelete    = "delete"
	OpUpdate    = "update" // replace the agent binary with the server's build

	OpFolderScan   = "folder-scan"   // what a project folder transfer would send
	OpFolderCheck  = "folder-check"  // state of a target folder
	OpFolderExport = "folder-export" // pack a project folder and upload it
	OpFolderImport = "folder-import" // download a packed folder and unpack it

	OpEnvScan   = "env-scan"   // what an agent-environment backup would contain, per tool
	OpEnvExport = "env-export" // pack one tool's environment and upload it
	OpEnvImport = "env-import" // download a packed environment and restore it (or plan it)
	OpEnvFiles  = "env-files"  // list one tool's environment file by file
	OpEnvFetch  = "env-fetch"  // pack some files of one tool's environment and upload them
)

// FolderRequest is the input of every folder operation.
type FolderRequest struct {
	Path       string `json:"path"`
	Mode       string `json:"mode,omitempty"`       // folder.ModeGit | folder.ModeAll
	TransferID string `json:"transferId,omitempty"` // export
	BlobSha256 string `json:"blobSha256,omitempty"` // import
	IfExists   string `json:"ifExists,omitempty"`   // import: folder.IfExistsSkip | IfExistsAddMissing
	// Exclude are patterns left out of a scan or export (see folder.Exclude).
	Exclude []string `json:"exclude,omitempty"`
}

// EnvRequest asks for an agent-environment operation. The agent decides
// which files belong to a tool's environment; the request only names it.
type EnvRequest struct {
	Tool       string   `json:"tool,omitempty"`
	TransferID string   `json:"transferId,omitempty"` // export
	BlobSha256 string   `json:"blobSha256,omitempty"` // import
	Items      []string `json:"items,omitempty"`      // import: entries to restore; empty = all
	Paths      []string `json:"paths,omitempty"`      // fetch: files or folders to pack; empty = all
	Mode       string   `json:"mode,omitempty"`       // import: add-missing | replace
	DryRun     bool     `json:"dryRun,omitempty"`     // import: plan only
}

// PathRule maps a path prefix on the source machine to the target machine.
type PathRule struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// ExportRequest asks an agent to package one session and upload it.
type ExportRequest struct {
	Tool       string `json:"tool"`
	SessionID  string `json:"sessionId"`
	TransferID string `json:"transferId"`
}

// ExportResult is the agent's answer to an ExportRequest.
type ExportResult struct {
	Sha256 string      `json:"sha256"`
	Size   int64       `json:"size"`
	Meta   SessionMeta `json:"meta"`
}

// ImportRequest asks an agent to download a bundle and install it.
type ImportRequest struct {
	Tool          string     `json:"tool"`
	BlobSha256    string     `json:"blobSha256"`
	PathRules     []PathRule `json:"pathRules"`
	TargetProject string     `json:"targetProject"`
	IncludeMemory bool       `json:"includeMemory"`
	DryRun        bool       `json:"dryRun"`
}

// Change is one rewrite the importer made or would make.
type Change struct {
	Kind   string `json:"kind"` // cwd | project-dir | session-id | path | history | memory | db-row
	Before string `json:"before"`
	After  string `json:"after"`
	Count  int    `json:"count"`
}

// ImportResult is the agent's answer to an ImportRequest.
type ImportResult struct {
	DryRun         bool     `json:"dryRun"`
	SessionID      string   `json:"sessionId"`
	OriginalID     string   `json:"originalId"`
	NewID          bool     `json:"newId"`
	Collision      string   `json:"collision"` // none | identical | different
	ProjectPath    string   `json:"projectPath"`
	ProjectExists  bool     `json:"projectExists"`
	Changes        []Change `json:"changes"`
	Warnings       []string `json:"warnings,omitempty"`
	Skipped        bool     `json:"skipped"`
	Verified       bool     `json:"verified"`
	ResumeCommand  string   `json:"resumeCommand,omitempty"`
	FilesWritten   int      `json:"filesWritten"`
	MessagesLoaded int      `json:"messagesLoaded"`
}

// DeleteRequest asks an agent to remove a session after it was moved.
// The agent refuses unless the session still has ExpectFingerprint, i.e. it
// has not changed since the export that the target verified.
type DeleteRequest struct {
	Tool              string `json:"tool"`
	SessionID         string `json:"sessionId"`
	ExpectFingerprint string `json:"expectFingerprint"`
	DryRun            bool   `json:"dryRun"`
}

// DeleteResult is the agent's answer to a DeleteRequest.
type DeleteResult struct {
	DryRun   bool     `json:"dryRun"`
	Removed  []string `json:"removed"`        // files or "table: n rows"
	Kept     []string `json:"kept,omitempty"` // shared data deliberately left in place
	Verified bool     `json:"verified"`       // the session is gone
}
