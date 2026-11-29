package server

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/agentenv"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/model"
)

// MCP tools for agent environments: list a device's skills, plugins,
// settings... (live, no backup needed), read single files, and with full
// access back them up and restore them onto another device.

func strList(desc string) map[string]any {
	return map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": desc}
}

func mcpEnvTools(full bool) []map[string]any {
	tools := []map[string]any{
		{
			"name":  "list_agent_environments",
			"title": "List agent setups",
			"description": "What each device's coding agents are set up with: settings, instruction files (CLAUDE.md, AGENTS.md…), skills, agents, commands, plugins, hooks, MCP servers, themes. " +
				"Asked live from online devices (no backup needed); offline devices show their latest backup. Also lists the stored environment backups with their backup_id.",
			"inputSchema": objSchema(map[string]any{
				"device": str("Only this device (id or name)."),
				"tool":   str("Only this agent.", model.Tools...),
			}),
			"annotations": readOnly,
		},
		{
			"name":        "list_environment_files",
			"title":       "List files of an agent setup",
			"description": "The files of one agent's setup on a device, live, or in a stored backup (backup_id). Paths are relative to the agent's folder (e.g. ~/.claude); use them with read_environment_file.",
			"inputSchema": objSchema(map[string]any{
				"device":    str("The device (id or name). Not needed with backup_id."),
				"tool":      str("The agent. Not needed with backup_id.", model.Tools...),
				"backup_id": str("Read a stored backup instead of the live device."),
				"under":     str("Only files under this path, e.g. skills/review or plugins."),
				"limit":     integer("Files to return (default 300).", 1, 5000),
			}),
			"annotations": readOnly,
		},
		{
			"name":        "read_environment_file",
			"title":       "Read a file of an agent setup",
			"description": "Read one file of an agent's setup (a skill's SKILL.md, settings.json, an agent or command definition…), live from the device or from a stored backup. \"MCP servers\" returns Claude Code's MCP server config. Lines that look like keys are flagged.",
			"inputSchema": objSchema(map[string]any{
				"path":      str("Path relative to the agent's folder, e.g. skills/review/SKILL.md, settings.json, or \"MCP servers\"."),
				"device":    str("The device (id or name). Not needed with backup_id."),
				"tool":      str("The agent. Not needed with backup_id.", model.Tools...),
				"backup_id": str("Read from a stored backup instead of the live device."),
				"max_chars": integer("Cut the content at this many characters (default 60000).", 1000, 1000000),
			}, "path"),
			"annotations": readOnly,
		},
	}
	if full {
		tools = append(tools,
			map[string]any{
				"name":        "backup_agent_environments",
				"title":       "Back up agent setups",
				"description": "Back up agent setups (skills, plugins, settings… never credentials or conversations) from every online device, or one device or agent. Unchanged setups are skipped unless force is true. Returns a job id for get_job.",
				"inputSchema": objSchema(map[string]any{
					"device": str("Only this device (id or name)."),
					"tool":   str("Only this agent.", model.Tools...),
					"force":  map[string]any{"type": "boolean", "description": "Store a new copy even when unchanged."},
				}),
				"annotations": map[string]any{"readOnlyHint": false, "destructiveHint": false, "idempotentHint": true, "openWorldHint": false},
			},
			map[string]any{
				"name":  "restore_agent_environment",
				"title": "Restore an agent setup",
				"description": "Restore a stored environment backup (or parts of it, such as one skill) onto a device; paths are rewritten for that device. " +
					"Mode add-missing (default) never touches existing files; replace overwrites differing files and keeps the old copies on the device. " +
					"Use dry_run first to see what would change. Returns a job id for get_job.",
				"inputSchema": objSchema(map[string]any{
					"backup_id":     str("The environment backup (from list_agent_environments)."),
					"target_device": str("Device to restore onto (id or name)."),
					"items":         strList("What to restore: items (\"skills\", \"settings.json\", \"MCP servers\") or paths inside them (\"skills/review\"). Empty = everything."),
					"mode":          str("add-missing (default) or replace.", agentenv.ModeAddMissing, agentenv.ModeReplace),
					"dry_run":       map[string]any{"type": "boolean", "description": "Only report what would be written."},
				}, "backup_id", "target_device"),
				"annotations": map[string]any{"readOnlyHint": false, "destructiveHint": true, "idempotentHint": true, "openWorldHint": false},
			},
		)
	}
	return tools
}

func (a mcpArgs) strs(k string) []string {
	var out []string
	switch v := a[k].(type) {
	case []any:
		for _, x := range v {
			if s, ok := x.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
	case string:
		for _, s := range strings.Split(v, ",") {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

func describeItems(b *strings.Builder, items []agentenv.Item, indent string) {
	for _, it := range items {
		what := fmt.Sprintf("%d files", it.Files)
		if it.Kind == agentenv.KindMCP {
			what = fmt.Sprintf("%d servers", it.Files)
		} else if !it.Dir {
			what = human(it.Bytes)
		}
		fmt.Fprintf(b, "%s- %s [%s] %s", indent, it.Name, it.Kind, what)
		if len(it.Children) > 0 {
			kids := it.Children
			more := ""
			if len(kids) > 40 {
				kids, more = kids[:40], fmt.Sprintf(" … and %d more", len(it.Children)-40)
			}
			fmt.Fprintf(b, ": %s%s", strings.Join(kids, ", "), more)
		}
		b.WriteString("\n")
	}
}

func (s *Server) mcpEnvTool(r *http.Request, name string, a mcpArgs) (string, any, error) {
	switch name {
	case "list_agent_environments":
		tool := a.str("tool")
		if tool != "" {
			if err := checkTool(tool); err != nil {
				return "", nil, err
			}
		}
		live, err := s.liveEnvs(r.Context(), a.str("device"), tool)
		if err != nil {
			return "", nil, err
		}
		backups, _ := s.store.EnvSnapshots(`ORDER BY created_at DESC LIMIT 2000`)
		var b strings.Builder
		for _, d := range live {
			fmt.Fprintf(&b, "## %s (device=%s)\n", d.DeviceName, d.DeviceID)
			mine := []EnvSnapshot{}
			for _, e := range backups {
				if e.DeviceID == d.DeviceID && (tool == "" || e.Tool == tool) {
					mine = append(mine, e)
				}
			}
			switch {
			case d.Online && d.Error != "":
				fmt.Fprintf(&b, "Couldn't ask it: %s\n", d.Error)
			case d.Online:
				if len(d.Tools) == 0 {
					b.WriteString("Online; no agent setup found.\n")
				}
				for _, sc := range d.Tools {
					fmt.Fprintf(&b, "\n%s (tool=%s) in %s, live: %d files, %s\n", toolName(sc.Tool), sc.Tool, sc.Root, sc.Files, human(sc.Bytes))
					describeItems(&b, sc.Items, "  ")
					for _, w := range sc.Warnings {
						fmt.Fprintf(&b, "  ! %s\n", w)
					}
				}
			default:
				b.WriteString("Offline. From its latest backups:\n")
				seen := map[string]bool{}
				for _, e := range mine {
					if seen[e.Tool] {
						continue
					}
					seen[e.Tool] = true
					fmt.Fprintf(&b, "\n%s (tool=%s) in %s, backed up %s:\n", toolName(e.Tool), e.Tool, e.Root, when(e.CreatedAt))
					describeItems(&b, e.Items, "  ")
				}
				if len(seen) == 0 {
					b.WriteString("  (no environment backups)\n")
				}
			}
			if len(mine) > 0 {
				b.WriteString("\nStored backups:\n")
				for i, e := range mine {
					if i == 10 {
						fmt.Fprintf(&b, "  … %d older\n", len(mine)-10)
						break
					}
					fmt.Fprintf(&b, "  - backup_id=%s %s, %s, %d files", e.ID, toolName(e.Tool), when(e.CreatedAt), e.Files)
					if len(e.Secrets) > 0 {
						fmt.Fprintf(&b, ", %d line(s) look like keys", len(e.Secrets))
					}
					b.WriteString("\n")
				}
			}
			b.WriteString("\n")
		}
		if len(live) == 0 {
			b.WriteString("No devices yet.")
		}
		return strings.TrimSpace(b.String()), map[string]any{"devices": live}, nil

	case "list_environment_files":
		var l agentenv.Listing
		src := ""
		if id := a.str("backup_id"); id != "" {
			e, err := s.store.EnvSnapshot(id)
			if err != nil {
				return "", nil, errors.New("no such environment backup")
			}
			f, err := s.openBlob(e.BlobSha)
			if err != nil {
				return "", nil, err
			}
			l, err = agentenv.ListArchive(f)
			f.Close()
			if err != nil {
				return "", nil, err
			}
			src = fmt.Sprintf("%s on %s, backup from %s", toolName(e.Tool), e.DeviceName, when(e.CreatedAt))
		} else {
			if err := checkTool(a.str("tool")); err != nil {
				return "", nil, err
			}
			d, err := s.onlineDevice(a.str("device"))
			if err != nil {
				return "", nil, err
			}
			if l, err = s.liveFiles(r.Context(), d, a.str("tool")); err != nil {
				return "", nil, err
			}
			src = fmt.Sprintf("%s on %s (live, %s)", toolName(a.str("tool")), d.Name, l.Scan.Root)
		}
		if err := filterFiles(&l, a.str("under")); err != nil {
			return "", nil, err
		}
		files := l.Files[:0:0]
		for _, f := range l.Files {
			if !f.Dir {
				files = append(files, f)
			}
		}
		total := len(files)
		files = files[:min(total, a.num("limit", 300, 1, 5000))]
		var b strings.Builder
		fmt.Fprintf(&b, "%s: %d of %d files\n", src, len(files), total)
		for _, f := range files {
			if f.Link != "" {
				fmt.Fprintf(&b, "- %s -> %s\n", f.Path, f.Link)
				continue
			}
			fmt.Fprintf(&b, "- %s (%s)\n", f.Path, human(f.Size))
		}
		if total > len(files) || l.Truncated {
			b.WriteString("More files; narrow with under or raise limit.")
		}
		return strings.TrimSpace(b.String()), map[string]any{"files": files, "total": total}, nil

	case "read_environment_file":
		var d Device
		id, tool := a.str("backup_id"), a.str("tool")
		if id == "" {
			if err := checkTool(tool); err != nil {
				return "", nil, err
			}
			var err error
			if d, err = s.onlineDevice(a.str("device")); err != nil {
				return "", nil, err
			}
		}
		f, data, source, err := s.readEnvFile(r.Context(), d, tool, id, a.str("path"), envInlineMax)
		if err != nil {
			return "", nil, err
		}
		if f.Link != "" {
			return fmt.Sprintf("%s is a link to %s", f.Path, f.Link), f, nil
		}
		out := fileOut(f, data, source)
		if out.Encoding != "utf-8" {
			return fmt.Sprintf("%s is a binary file (%s); download it through the REST API.", f.Path, human(f.Size)), out.File, nil
		}
		text := out.Content
		if max := a.num("max_chars", 60000, 1000, 1000000); len(text) > max {
			text = cutUTF8(text, max) + fmt.Sprintf("\n\n[… cut at %d of %d characters; ask again with a larger max_chars]", max, len(out.Content))
		}
		head := fmt.Sprintf("%s (%s, %s)", f.Path, human(f.Size), source)
		if len(out.Secrets) > 0 {
			head += "\nWarning: " + strings.Join(out.Secrets, "; ")
		}
		return head + "\n\n" + text, nil, nil

	case "backup_agent_environments":
		j, err := s.jobs.StartEnvBackup(EnvBackupParams{DeviceID: a.str("device"), Tool: a.str("tool"), Force: a.flag("force")})
		if err != nil {
			return "", nil, err
		}
		return fmt.Sprintf("Backup started: job_id=%s. Check it with get_job.", j.ID), map[string]any{"jobId": j.ID}, nil

	case "restore_agent_environment":
		q := EnvRestoreParams{TargetDeviceID: a.str("target_device"), Items: a.strs("items"), Mode: a.str("mode")}
		if a.flag("dry_run") {
			out, err := s.jobs.EnvRestorePlan(r.Context(), a.str("backup_id"), q)
			if err != nil {
				return "", nil, err
			}
			plan := out["plan"].(agentenv.Result)
			var b strings.Builder
			fmt.Fprintf(&b, "Restoring into %s (%s) would:\n", plan.Root, modeLabel(plan.Mode))
			for _, it := range plan.Items {
				fmt.Fprintf(&b, "- %s: %d new, %d different, %d already the same\n", it.Name, it.New, it.Changed, it.Same)
			}
			for _, c := range plan.Changes[:min(len(plan.Changes), 100)] {
				fmt.Fprintf(&b, "  %s %s\n", c.Status, c.Path)
			}
			for _, rule := range plan.Rewrites {
				fmt.Fprintf(&b, "Paths rewritten: %s\n", rule)
			}
			for _, w := range plan.Warnings {
				fmt.Fprintf(&b, "Warning: %s\n", w)
			}
			if plan.Running {
				b.WriteString("The agent is running there; restart it after the restore.\n")
			}
			return strings.TrimSpace(b.String()), plan, nil
		}
		j, err := s.jobs.StartEnvRestore(a.str("backup_id"), q)
		if err != nil {
			return "", nil, err
		}
		return fmt.Sprintf("Restore started: job_id=%s. Check it with get_job.", j.ID), map[string]any{"jobId": j.ID}, nil
	}
	return "", nil, errors.New("unknown tool")
}
