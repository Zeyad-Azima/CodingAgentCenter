package server

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
)

func dirSize(p string) (n int64) {
	filepath.WalkDir(p, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if info, err := d.Info(); err == nil {
				n += info.Size()
			}
		}
		return nil
	})
	return n
}

type storageDevice struct {
	DeviceID  string `json:"deviceId"`
	Name      string `json:"name"`
	Bytes     int64  `json:"bytes"`
	Snapshots int    `json:"snapshots"`
}

type storageSession struct {
	DeviceID    string `json:"deviceId"`
	DeviceName  string `json:"deviceName"`
	Tool        string `json:"tool"`
	SessionID   string `json:"sessionId"`
	ProjectPath string `json:"projectPath"`
	Title       string `json:"title"`
	Bytes       int64  `json:"bytes"`
	Snapshots   int    `json:"snapshots"`
}

// handleStorage reports where the data volume's space goes.
func (s *Server) handleStorage(w http.ResponseWriter, r *http.Request) {
	db := s.store.db
	out := map[string]any{}
	out["backupsBytes"] = dirSize(s.blobs.root)
	var dbBytes int64
	for _, f := range []string{"cac.db", "cac.db-wal", "cac.db-shm"} {
		if st, err := os.Stat(filepath.Join(s.cfg.DataDir, f)); err == nil {
			dbBytes += st.Size()
		}
	}
	out["indexBytes"] = dbBytes + dirSize(filepath.Join(s.cfg.DataDir, "transcripts"))
	if total, free, ok := diskSpace(s.cfg.DataDir); ok {
		out["diskTotal"], out["diskFree"] = total, free
	}

	devs := []storageDevice{}
	rows, err := db.Query(`
	  SELECT u.device_id, COALESCE(d.name, MAX(u.device_name)), SUM(u.sz), SUM(u.n)
	  FROM (SELECT device_id, device_name, blob_sha, MAX(size_bytes) sz, COUNT(*) n FROM snapshots GROUP BY device_id, blob_sha) u
	  LEFT JOIN devices d ON d.id = u.device_id
	  GROUP BY u.device_id ORDER BY 3 DESC`)
	if err == nil {
		for rows.Next() {
			var x storageDevice
			if rows.Scan(&x.DeviceID, &x.Name, &x.Bytes, &x.Snapshots) == nil {
				devs = append(devs, x)
			}
		}
		rows.Close()
	}
	out["devices"] = devs

	top := []storageSession{}
	rows, err = db.Query(`
	  SELECT u.device_id, COALESCE(d.name, ''), u.tool, u.session_id,
	         (SELECT project_path FROM snapshots m WHERE m.device_id=u.device_id AND m.tool=u.tool AND m.session_id=u.session_id ORDER BY created_at DESC LIMIT 1),
	         (SELECT COALESCE(title,'') FROM snapshots m WHERE m.device_id=u.device_id AND m.tool=u.tool AND m.session_id=u.session_id ORDER BY created_at DESC LIMIT 1),
	         SUM(u.sz), SUM(u.n)
	  FROM (SELECT device_id, tool, session_id, blob_sha, MAX(size_bytes) sz, COUNT(*) n FROM snapshots GROUP BY device_id, tool, session_id, blob_sha) u
	  LEFT JOIN devices d ON d.id = u.device_id
	  GROUP BY u.device_id, u.tool, u.session_id ORDER BY 7 DESC LIMIT 8`)
	if err == nil {
		for rows.Next() {
			var x storageSession
			if rows.Scan(&x.DeviceID, &x.DeviceName, &x.Tool, &x.SessionID, &x.ProjectPath, &x.Title, &x.Bytes, &x.Snapshots) == nil {
				top = append(top, x)
			}
		}
		rows.Close()
	}
	out["topSessions"] = top

	p := s.retention()
	out["retention"] = p
	if pv, _, _, err := s.previewRetention(p); err == nil {
		out["preview"] = pv
	}
	var last int64
	last, _ = strconv.ParseInt(s.store.Setting("retention.lastRun", "0"), 10, 64)
	out["lastCleanup"] = last
	writeJSON(w, 200, out)
}

func (s *Server) handlePutRetention(w http.ResponseWriter, r *http.Request) {
	var p RetentionPolicy
	if err := readJSON(r, &p); err != nil {
		writeErr(w, 400, err)
		return
	}
	if err := p.validate(); err != nil {
		writeErr(w, 400, err)
		return
	}
	b, _ := json.Marshal(p)
	if err := s.store.SetSetting("retention", string(b)); err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, p)
}

func (s *Server) handleRetentionPreview(w http.ResponseWriter, r *http.Request) {
	var p RetentionPolicy
	if err := readJSON(r, &p); err != nil {
		writeErr(w, 400, err)
		return
	}
	if err := p.validate(); err != nil {
		writeErr(w, 400, err)
		return
	}
	pv, _, _, err := s.previewRetention(p)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, pv)
}

func (s *Server) handleRetentionRun(w http.ResponseWriter, r *http.Request) {
	if !s.retention().Enabled {
		writeErr(w, 409, errors.New("turn on the cleanup rules first"))
		return
	}
	j, err := s.jobs.StartPrune("manual")
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, 202, j)
}
