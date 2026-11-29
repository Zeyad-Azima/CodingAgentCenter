package server

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/agentenv"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/ids"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/model"
)

// Browsing agent environments: what skills, plugins, settings and so on a
// device has right now (asked live, no backup needed), or what a stored
// backup holds, down to single files.

const (
	envInlineMax = 2 << 20  // a file returned inside JSON
	envRawMax    = 64 << 20 // a file returned as itself
)

// findDevice accepts a device id or, failing that, its name.
func (s *Server) findDevice(ref string) (Device, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return Device{}, errors.New("name a device")
	}
	devs, err := s.store.Devices()
	if err != nil {
		return Device{}, err
	}
	var byName []Device
	for _, d := range devs {
		if d.ID == ref {
			return d, nil
		}
		if strings.EqualFold(d.Name, ref) || strings.EqualFold(d.Hostname, ref) {
			byName = append(byName, d)
		}
	}
	switch len(byName) {
	case 1:
		return byName[0], nil
	case 0:
		return Device{}, fmt.Errorf("no device %q", ref)
	}
	return Device{}, fmt.Errorf("%d devices are called %q; use the device id", len(byName), ref)
}

// envAgentErr for browsing: old agents don't know these operations.
func envBrowseErr(dev Device, err error) error {
	if err != nil && strings.Contains(err.Error(), "unsupported operation") {
		return fmt.Errorf("the agent on %s is too old to browse agent environments; update it from Devices", dev.Name)
	}
	return err
}

func (s *Server) onlineDevice(ref string) (Device, error) {
	d, err := s.findDevice(ref)
	if err != nil {
		return d, err
	}
	if !s.hub.Online(d.ID) {
		return d, fmt.Errorf("%s is offline: %w", d.Name, ErrOffline)
	}
	return d, nil
}

func checkTool(tool string) error {
	if !model.KnownTool(tool) {
		return fmt.Errorf("unknown tool %q (one of %s)", tool, strings.Join(model.Tools, ", "))
	}
	return nil
}

// LiveEnv is one device's environments as they are right now.
type LiveEnv struct {
	DeviceID   string          `json:"deviceId"`
	DeviceName string          `json:"deviceName"`
	Online     bool            `json:"online"`
	Tools      []agentenv.Scan `json:"tools"`
	Error      string          `json:"error,omitempty"`
}

// liveEnvs asks devices (all when ref is empty) what each tool's setup
// holds. Offline devices are listed with no tools.
func (s *Server) liveEnvs(ctx context.Context, ref, tool string) ([]LiveEnv, error) {
	var devs []Device
	if ref != "" {
		d, err := s.findDevice(ref)
		if err != nil {
			return nil, err
		}
		devs = []Device{d}
	} else {
		all, err := s.store.Devices()
		if err != nil {
			return nil, err
		}
		devs = all
	}
	out := make([]LiveEnv, len(devs))
	var wg sync.WaitGroup
	for i, d := range devs {
		out[i] = LiveEnv{DeviceID: d.ID, DeviceName: d.Name, Online: s.hub.Online(d.ID), Tools: []agentenv.Scan{}}
		if !out[i].Online {
			continue
		}
		wg.Add(1)
		go func(e *LiveEnv, d Device) {
			defer wg.Done()
			var scans []agentenv.Scan
			if err := s.hub.Call(ctx, d.ID, model.OpEnvScan, model.EnvRequest{Tool: tool}, &scans, time.Minute); err != nil {
				e.Error = envAgentErr(d, err).Error()
				return
			}
			for _, sc := range scans {
				if len(sc.Items) > 0 || len(sc.Warnings) > 0 {
					e.Tools = append(e.Tools, sc)
				}
			}
		}(&out[i], d)
	}
	wg.Wait()
	sort.SliceStable(out, func(a, b int) bool { return out[a].DeviceName < out[b].DeviceName })
	return out, nil
}

// liveFiles lists one tool's environment on a device, file by file.
func (s *Server) liveFiles(ctx context.Context, d Device, tool string) (agentenv.Listing, error) {
	var l agentenv.Listing
	err := s.hub.Call(ctx, d.ID, model.OpEnvFiles, model.EnvRequest{Tool: tool}, &l, 2*time.Minute)
	return l, envBrowseErr(d, err)
}

// liveFetch has the agent pack the picked files and upload them. The
// stored file is only for this caller: call release when done with it.
func (s *Server) liveFetch(ctx context.Context, d Device, tool string, paths []string) (agentenv.Export, func(), error) {
	r := s.jobs
	tid := ids.Token(12)
	r.transfersMu.Lock()
	r.transfers[tid] = d.ID
	r.transfersMu.Unlock()
	defer func() {
		r.transfersMu.Lock()
		delete(r.transfers, tid)
		r.transfersMu.Unlock()
	}()
	var ex agentenv.Export
	err := s.hub.Call(ctx, d.ID, model.OpEnvFetch, model.EnvRequest{Tool: tool, TransferID: tid, Paths: paths}, &ex, 10*time.Minute)
	if err != nil {
		if strings.Contains(err.Error(), agentenv.ErrNotFound.Error()) {
			err = agentenv.ErrNotFound
		}
		return ex, nil, envBrowseErr(d, err)
	}
	release := func() {
		if !s.store.BlobReferenced(ex.Sha256) {
			s.blobs.Remove(ex.Sha256)
		}
	}
	if !s.blobs.Has(ex.Sha256) {
		return ex, nil, errors.New("the upload is missing on the server")
	}
	return ex, release, nil
}

func (s *Server) openBlob(sha string) (*os.File, error) {
	p, err := s.blobs.Path(sha)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, errors.New("the stored file is missing on the server")
	}
	return f, nil
}

// envFileOut is a file read out of an environment.
type envFileOut struct {
	agentenv.File
	Encoding string   `json:"encoding"` // utf-8 | base64
	Content  string   `json:"content"`
	Secrets  []string `json:"secrets,omitempty"`
	Source   string   `json:"source"` // live | backup
}

func fileOut(f agentenv.File, data []byte, source string) envFileOut {
	o := envFileOut{File: f, Source: source, Secrets: agentenv.FileSecretHints(f.Path, data)}
	if utf8.Valid(data) {
		o.Encoding, o.Content = "utf-8", string(data)
	} else {
		o.Encoding, o.Content = "base64", base64.StdEncoding.EncodeToString(data)
	}
	return o
}

// readEnvFile reads one file, live from a device or from a backup.
func (s *Server) readEnvFile(ctx context.Context, d Device, tool, backupID, name string, max int64) (agentenv.File, []byte, string, error) {
	if backupID != "" {
		e, err := s.store.EnvSnapshot(backupID)
		if err != nil {
			return agentenv.File{}, nil, "", errors.New("no such environment backup")
		}
		f, err := s.openBlob(e.BlobSha)
		if err != nil {
			return agentenv.File{}, nil, "", err
		}
		defer f.Close()
		file, data, err := agentenv.ArchiveFile(f, name, max)
		return file, data, "backup", err
	}
	clean, err := agentenv.CleanPaths([]string{name})
	if err != nil {
		return agentenv.File{}, nil, "", err
	}
	if len(clean) != 1 {
		return agentenv.File{}, nil, "", errors.New("name one file, not the whole folder")
	}
	ex, release, err := s.liveFetch(ctx, d, tool, clean)
	if err != nil {
		return agentenv.File{}, nil, "", err
	}
	defer release()
	f, err := s.openBlob(ex.Sha256)
	if err != nil {
		return agentenv.File{}, nil, "", err
	}
	defer f.Close()
	file, data, err := agentenv.ArchiveFile(f, clean[0], max)
	return file, data, "live", err
}

func envErrCode(err error) int {
	switch {
	case errors.Is(err, agentenv.ErrNotFound):
		return 404
	case errors.Is(err, ErrOffline):
		return 409
	case errors.Is(err, agentenv.ErrTooLarge):
		return 413
	}
	return 400
}

// ---------- REST ----------

// v1EnvBackups lists stored environment backups: ?device=&tool=&limit=
func (s *Server) v1EnvBackups(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	where, args := []string{}, []any{}
	if v := q.Get("device"); v != "" {
		d, err := s.findDevice(v)
		if err != nil {
			writeErr(w, 404, err)
			return
		}
		where, args = append(where, "device_id=?"), append(args, d.ID)
	}
	if v := q.Get("tool"); v != "" {
		where, args = append(where, "tool=?"), append(args, v)
	}
	limit, offset := pageArgs(r, 200, 2000)
	clause := ""
	if len(where) > 0 {
		clause = "WHERE " + strings.Join(where, " AND ") + " "
	}
	list, err := s.store.EnvSnapshots(clause+fmt.Sprintf("ORDER BY created_at DESC LIMIT %d OFFSET %d", limit, offset), args...)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	if list == nil {
		list = []EnvSnapshot{}
	}
	writeJSON(w, 200, map[string]any{"backups": list, "limit": limit, "offset": offset, "settings": s.envSettings()})
}

// v1EnvLive is every device's (or one device's) setup right now.
func (s *Server) v1EnvLive(w http.ResponseWriter, r *http.Request) {
	ref, tool := r.PathValue("device"), r.URL.Query().Get("tool")
	if ref == "" {
		ref = r.URL.Query().Get("device")
	}
	if tool != "" {
		if err := checkTool(tool); err != nil {
			writeErr(w, 400, err)
			return
		}
	}
	out, err := s.liveEnvs(r.Context(), ref, tool)
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	if r.PathValue("device") != "" {
		writeJSON(w, 200, out[0])
		return
	}
	writeJSON(w, 200, map[string]any{"devices": out})
}

func (s *Server) v1EnvBackup(w http.ResponseWriter, r *http.Request) {
	e, err := s.store.EnvSnapshot(r.PathValue("id"))
	if err != nil {
		writeErr(w, 404, errors.New("no such environment backup"))
		return
	}
	writeJSON(w, 200, e)
}

// filterFiles keeps the files under ?under=.
func filterFiles(l *agentenv.Listing, under string) error {
	if under == "" {
		return nil
	}
	clean, err := agentenv.CleanPaths([]string{under})
	if err != nil || len(clean) == 0 {
		return err
	}
	p := clean[0]
	kept := l.Files[:0]
	for _, f := range l.Files {
		if f.Path == p || strings.HasPrefix(f.Path, p+"/") || (p == "MCP servers" && f.Path == agentenv.MCPFile) {
			kept = append(kept, f)
		}
	}
	l.Files = kept
	return nil
}

// v1EnvFiles lists files, live (/devices/{device}/environments/{tool}/files)
// or in a backup (/environments/{id}/files). ?under= narrows it to a folder.
func (s *Server) v1EnvFiles(w http.ResponseWriter, r *http.Request) {
	var l agentenv.Listing
	if id := r.PathValue("id"); id != "" {
		e, err := s.store.EnvSnapshot(id)
		if err != nil {
			writeErr(w, 404, errors.New("no such environment backup"))
			return
		}
		f, err := s.openBlob(e.BlobSha)
		if err != nil {
			writeErr(w, 500, err)
			return
		}
		l, err = agentenv.ListArchive(f)
		f.Close()
		if err != nil {
			writeErr(w, 500, err)
			return
		}
		l.Scan.Secrets = e.Secrets
	} else {
		tool := r.PathValue("tool")
		if err := checkTool(tool); err != nil {
			writeErr(w, 400, err)
			return
		}
		d, err := s.onlineDevice(r.PathValue("device"))
		if err != nil {
			writeErr(w, envErrCode(err), err)
			return
		}
		if l, err = s.liveFiles(r.Context(), d, tool); err != nil {
			writeErr(w, envErrCode(err), err)
			return
		}
	}
	if err := filterFiles(&l, r.URL.Query().Get("under")); err != nil {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, 200, l)
}

// v1EnvFile returns one file: JSON with its content (text as is, anything
// else base64), or the bytes themselves with ?raw=1.
func (s *Server) v1EnvFile(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	name := q.Get("path")
	if name == "" {
		writeErr(w, 400, errors.New("path is required, e.g. ?path=skills/review/SKILL.md"))
		return
	}
	raw := q.Get("raw") == "1" || q.Get("raw") == "true"
	max := int64(envInlineMax)
	if raw {
		max = envRawMax
	}
	var d Device
	tool, id := r.PathValue("tool"), r.PathValue("id")
	if id == "" {
		if err := checkTool(tool); err != nil {
			writeErr(w, 400, err)
			return
		}
		var err error
		if d, err = s.onlineDevice(r.PathValue("device")); err != nil {
			writeErr(w, envErrCode(err), err)
			return
		}
	}
	f, data, source, err := s.readEnvFile(r.Context(), d, tool, id, name, max)
	if err != nil {
		writeErr(w, envErrCode(err), err)
		return
	}
	if !raw {
		writeJSON(w, 200, fileOut(f, data, source))
		return
	}
	ct := "application/octet-stream"
	if utf8.Valid(data) {
		ct = "text/plain; charset=utf-8"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Disposition", attachment(path.Base(f.Path)))
	w.Write(data)
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func attachment(name string) string {
	name = strings.Trim(unsafeName.ReplaceAllString(name, "-"), "-.")
	if name == "" {
		name = "download"
	}
	return `attachment; filename="` + name + `"`
}

// v1EnvArchive downloads a tar.gz of the picked parts (?path=, repeatable;
// none = everything), live or from a backup. Restoring it needs no tool of
// ours: it unpacks into the tool's folder (MCP servers are in .cac/).
func (s *Server) v1EnvArchive(w http.ResponseWriter, r *http.Request) {
	paths, err := agentenv.CleanPaths(r.URL.Query()["path"])
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	label := strings.Join(paths, "+")
	if label == "" {
		label = "all"
	}
	var src *os.File
	var name string
	if id := r.PathValue("id"); id != "" {
		e, err := s.store.EnvSnapshot(id)
		if err != nil {
			writeErr(w, 404, errors.New("no such environment backup"))
			return
		}
		if src, err = s.openBlob(e.BlobSha); err != nil {
			writeErr(w, 500, err)
			return
		}
		defer src.Close()
		name = fmt.Sprintf("%s-%s-%s-%s.tar.gz", e.DeviceName, e.Tool, time.UnixMilli(e.CreatedAt).UTC().Format("20060102-1504"), label)
		if len(paths) > 0 {
			tmp, err := os.CreateTemp("", "cac-env-*.tgz")
			if err != nil {
				writeErr(w, 500, err)
				return
			}
			defer os.Remove(tmp.Name())
			defer tmp.Close()
			if _, err := agentenv.FilterArchive(src, paths, tmp); err != nil {
				writeErr(w, envErrCode(err), err)
				return
			}
			src = tmp
		}
	} else {
		tool := r.PathValue("tool")
		if err := checkTool(tool); err != nil {
			writeErr(w, 400, err)
			return
		}
		d, err := s.onlineDevice(r.PathValue("device"))
		if err != nil {
			writeErr(w, envErrCode(err), err)
			return
		}
		ex, release, err := s.liveFetch(r.Context(), d, tool, paths)
		if err != nil {
			writeErr(w, envErrCode(err), err)
			return
		}
		defer release()
		if src, err = s.openBlob(ex.Sha256); err != nil {
			writeErr(w, 500, err)
			return
		}
		defer src.Close()
		name = fmt.Sprintf("%s-%s-%s.tar.gz", d.Name, tool, label)
	}
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		writeErr(w, 500, err)
		return
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", attachment(name))
	if st, err := src.Stat(); err == nil {
		w.Header().Set("Content-Length", fmt.Sprint(st.Size()))
	}
	io.Copy(w, src)
}
