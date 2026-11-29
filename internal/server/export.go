package server

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/export"
)

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

func slug(s string, n int) string {
	s = strings.Trim(slugRe.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if len(s) > n {
		s = strings.TrimRight(s[:n], "-")
	}
	return s
}

// exportName is "<project>-<title>-<short id>" without odd characters.
func exportName(x Snapshot) string {
	parts := []string{}
	if p := x.ProjectPath; p != "" {
		segs := strings.Split(strings.TrimRight(p, "/"), "/")
		parts = append(parts, slug(segs[len(segs)-1], 30))
	}
	if t := slug(x.Title, 50); t != "" {
		parts = append(parts, t)
	}
	id := x.SessionID
	if len(id) > 8 {
		id = id[:8]
	}
	parts = append(parts, slug(id, 8))
	out := []string{}
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, "-")
}

func exportOptions(format, thinking, tools string) (string, export.Options, error) {
	if format != "md" && format != "html" {
		return "", export.Options{}, errors.New("format must be md or html")
	}
	o := export.Options{Thinking: thinking == "1" || thinking == "true", Tools: tools}
	o.Normalize()
	return format, o, nil
}

// writeExport renders one snapshot.
func (s *Server) writeExport(w io.Writer, x Snapshot, format string, o export.Options) error {
	entries, err := s.index.Entries(x.ID)
	if err != nil {
		return err
	}
	m := export.Meta{Title: x.Title, Project: x.ProjectPath, Device: x.DeviceName, Tool: x.Tool, SessionID: x.SessionID, SnapshotAt: x.CreatedAt, Messages: x.MessageCount}
	if format == "html" {
		return export.HTML(w, m, entries, o)
	}
	return export.Markdown(w, m, entries, o)
}

// handleExport downloads one conversation: ?snapshot=ID or
// ?device=&tool=&session= (its latest backup), &format=md|html.
func (s *Server) handleExport(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	format, o, err := exportOptions(q.Get("format"), q.Get("thinking"), q.Get("tools"))
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	id := q.Get("snapshot")
	if id == "" {
		last, ok := s.store.LatestSnapshot(q.Get("device"), q.Get("tool"), q.Get("session"))
		if !ok {
			writeErr(w, 404, errors.New("this session has no backup yet; back it up to export it"))
			return
		}
		id = last.ID
	}
	x, err := s.store.Snapshot(id)
	if err != nil {
		writeErr(w, 404, errors.New("snapshot not found"))
		return
	}
	var buf bytes.Buffer
	if err := s.writeExport(&buf, x, format, o); err != nil {
		writeErr(w, 500, err)
		return
	}
	ctype := "text/markdown; charset=utf-8"
	if format == "html" {
		ctype = "text/html; charset=utf-8"
		// Opened from the dashboard's origin it must not run anything either.
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src data:; sandbox")
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.%s"`, exportName(x), format))
	w.Write(buf.Bytes())
}

// handleExportZip downloads several conversations (their latest backups) as
// a zip, one folder per device.
func (s *Server) handleExportZip(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Sessions []SessionRef `json:"sessions"`
		Format   string       `json:"format"`
		Thinking bool         `json:"thinking"`
		Tools    string       `json:"tools"`
	}
	if err := readJSON(r, &b); err != nil {
		writeErr(w, 400, err)
		return
	}
	format, o, err := exportOptions(b.Format, fmt.Sprint(b.Thinking), b.Tools)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	if len(b.Sessions) == 0 || len(b.Sessions) > 1000 {
		writeErr(w, 400, errors.New("pick between 1 and 1000 sessions"))
		return
	}
	var snaps []Snapshot
	missing := 0
	for _, ref := range b.Sessions {
		if x, ok := s.store.LatestSnapshot(ref.DeviceID, ref.Tool, ref.SessionID); ok {
			snaps = append(snaps, x)
		} else {
			missing++
		}
	}
	if len(snaps) == 0 {
		writeErr(w, 404, errors.New("none of these sessions has a backup yet; back them up to export them"))
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="conversations-%s.zip"`, time.Now().Format("2006-01-02")))
	w.Header().Set("X-Export-Missing", fmt.Sprint(missing))
	zw := zip.NewWriter(w)
	used := map[string]int{}
	for _, x := range snaps {
		name := slug(x.DeviceName, 40) + "/" + exportName(x)
		if n := used[name]; n > 0 {
			used[name]++
			name = fmt.Sprintf("%s-%d", name, n+1)
		} else {
			used[name] = 1
		}
		f, err := zw.CreateHeader(&zip.FileHeader{Name: name + "." + format, Method: zip.Deflate, Modified: time.UnixMilli(x.CreatedAt)})
		if err != nil {
			s.log.Warn("export zip", "err", err)
			return
		}
		if err := s.writeExport(f, x, format, o); err != nil {
			fmt.Fprintf(f, "\n\n(export failed: %v)\n", err)
		}
	}
	zw.Close()
}
