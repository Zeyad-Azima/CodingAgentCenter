package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	mrand "math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/offsite"
)

// OffsiteConfig says where the encrypted off-site copy goes.
type OffsiteConfig struct {
	Enabled    bool   `json:"enabled"`
	Kind       string `json:"kind"` // "s3" | "folder"
	Endpoint   string `json:"endpoint"`
	Region     string `json:"region"`
	Bucket     string `json:"bucket"`
	Prefix     string `json:"prefix"`
	AccessKey  string `json:"accessKey"`
	SecretKey  string `json:"secretKey,omitempty"` // write-only: never sent to the browser
	Folder     string `json:"folder"`              // inside Config.OffsiteRoot
	EveryHours int    `json:"everyHours"`          // how often to sync
	KeepDays   int    `json:"keepDays"`            // how long removed backups stay off-site
}

// OffsiteStatus is what the last sync found.
type OffsiteStatus struct {
	LastAt          int64  `json:"lastAt"`
	OK              bool   `json:"ok"`
	Error           string `json:"error,omitempty"`
	Snapshots       int    `json:"snapshots"` // in the newest manifest
	Sessions        int    `json:"sessions"`
	Objects         int    `json:"objects"` // encrypted files at the destination
	Bytes           int64  `json:"bytes"`
	Uploaded        int    `json:"uploaded"`
	UploadedBytes   int64  `json:"uploadedBytes"`
	Removed         int    `json:"removed"`
	Verified        int    `json:"verified"`
	RemoteOnly      int    `json:"remoteOnly"` // sessions with no backup on this server
	RemoteOnlyBytes int64  `json:"remoteOnlyBytes"`
	Manifests       int    `json:"manifests"`
	Retired         int    `json:"retired"` // removed here, still kept off-site for KeepDays
}

const (
	keyOffsiteConfig = "offsite.config"
	keyOffsiteKey    = "offsite.key"
	keyOffsiteHeader = "offsite.header"
	keyOffsiteStatus = "offsite.status"
	keyOffsiteLast   = "offsite.lastRun"
)

func (c *OffsiteConfig) defaults() {
	if c.EveryHours <= 0 {
		c.EveryHours = 24
	}
	if c.KeepDays <= 0 {
		c.KeepDays = 30
	}
	c.Endpoint = strings.TrimRight(strings.TrimSpace(c.Endpoint), "/")
	c.Bucket = strings.TrimSpace(c.Bucket)
	c.Region = strings.TrimSpace(c.Region)
	c.Prefix = strings.Trim(strings.TrimSpace(c.Prefix), "/")
	c.AccessKey = strings.TrimSpace(c.AccessKey)
	c.SecretKey = strings.TrimSpace(c.SecretKey)
	c.Folder = strings.Trim(strings.TrimSpace(c.Folder), "/")
}

func (c OffsiteConfig) validateSchedule() error {
	if c.EveryHours < 1 || c.EveryHours > 24*30 {
		return errors.New("sync every 1 to 720 hours")
	}
	if c.KeepDays < 1 || c.KeepDays > 3650 {
		return errors.New("keep removed backups off-site for 1 to 3650 days")
	}
	return nil
}

func (s *Server) offsiteConfig() (OffsiteConfig, bool) {
	var c OffsiteConfig
	v := s.store.Setting(keyOffsiteConfig, "")
	if v == "" || json.Unmarshal([]byte(v), &c) != nil {
		return c, false
	}
	c.defaults()
	return c, true
}

func (s *Server) offsiteKeys() (*offsite.Keys, offsite.Header, error) {
	var h offsite.Header
	m, err := base64.StdEncoding.DecodeString(s.store.Setting(keyOffsiteKey, ""))
	if err != nil || len(m) != 32 {
		return nil, h, errors.New("the off-site copy isn't set up")
	}
	if err := json.Unmarshal([]byte(s.store.Setting(keyOffsiteHeader, "")), &h); err != nil {
		return nil, h, errors.New("the off-site copy isn't set up")
	}
	k, err := offsite.KeysFromMaster(m)
	return k, h, err
}

func (s *Server) offsiteStatus() OffsiteStatus {
	var st OffsiteStatus
	json.Unmarshal([]byte(s.store.Setting(keyOffsiteStatus, "{}")), &st)
	return st
}

func (s *Server) saveOffsiteStatus(st OffsiteStatus) {
	b, _ := json.Marshal(st)
	s.store.SetSetting(keyOffsiteStatus, string(b))
	s.events.Publish(Event{Type: "offsite"})
}

// folderPath resolves the Folder destination inside the mounted root.
func (s *Server) folderPath(sub string) (string, error) {
	root := s.cfg.OffsiteRoot
	if root == "" {
		return "", errors.New("no folder is mounted for off-site copies")
	}
	if st, err := os.Stat(root); err != nil || !st.IsDir() {
		return "", fmt.Errorf("the off-site folder %s isn't mounted (set CAC_OFFSITE_DIR in .env, then ./setup.sh update)", root)
	}
	if sub == "" {
		return root, nil
	}
	clean := filepath.Clean("/" + sub)
	if clean != "/"+sub || strings.Contains(sub, "\\") {
		return "", errors.New("use a plain folder name like cac-backups")
	}
	return filepath.Join(root, sub), nil
}

func (s *Server) offsiteDest(c OffsiteConfig) (offsite.Dest, error) {
	switch c.Kind {
	case "s3":
		d := &offsite.S3{Endpoint: c.Endpoint, Region: c.Region, Bucket: c.Bucket, Prefix: c.Prefix, AccessKey: c.AccessKey, SecretKey: c.SecretKey,
			Client: &http.Client{
				Transport:     &http.Transport{Proxy: http.ProxyFromEnvironment, ResponseHeaderTimeout: 2 * time.Minute, TLSHandshakeTimeout: 20 * time.Second, IdleConnTimeout: time.Minute},
				CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			}}
		if err := d.Validate(); err != nil {
			return nil, err
		}
		return d, nil
	case "folder":
		p, err := s.folderPath(c.Folder)
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(p, 0o700); err != nil {
			return nil, fmt.Errorf("can't create the folder: %v", err)
		}
		return offsite.Folder{Root: p}, nil
	}
	return nil, errors.New("choose where to keep the copy")
}

// probe checks that the destination can be written, read back and cleaned up.
func probe(ctx context.Context, d offsite.Dest) error {
	b := make([]byte, 6)
	rand.Read(b)
	name := "cac-probe-" + hex.EncodeToString(b) + ".tmp"
	data := []byte("CodingAgentCenter write test " + name)
	sum := sha256.Sum256(data)
	if err := d.Put(ctx, name, strings.NewReader(string(data)), int64(len(data)), hex.EncodeToString(sum[:])); err != nil {
		return fmt.Errorf("writing failed: %w", err)
	}
	defer d.Delete(context.Background(), name)
	rc, err := d.Get(ctx, name)
	if err != nil {
		return fmt.Errorf("reading back failed: %w", err)
	}
	got, _ := io.ReadAll(io.LimitReader(rc, 1<<10))
	rc.Close()
	if string(got) != string(data) {
		return errors.New("what was read back differs from what was written")
	}
	if _, err := d.List(ctx, "cac-probe-"); err != nil {
		return fmt.Errorf("listing failed: %w", err)
	}
	if err := d.Delete(ctx, name); err != nil {
		return fmt.Errorf("deleting failed: %w", err)
	}
	return nil
}

func getHeader(ctx context.Context, d offsite.Dest) (offsite.Header, bool, error) {
	rc, err := d.Get(ctx, offsite.HeaderName)
	if errors.Is(err, offsite.ErrNotFound) {
		return offsite.Header{}, false, nil
	}
	if err != nil {
		return offsite.Header{}, false, err
	}
	defer rc.Close()
	b, err := io.ReadAll(io.LimitReader(rc, 64<<10))
	if err != nil {
		return offsite.Header{}, false, err
	}
	h, err := offsite.ParseHeader(b)
	return h, err == nil, err
}

func putBytes(ctx context.Context, d offsite.Dest, name string, b []byte) error {
	sum := sha256.Sum256(b)
	return d.Put(ctx, name, strings.NewReader(string(b)), int64(len(b)), hex.EncodeToString(sum[:]))
}

// putEncrypted encrypts r to a temp file (to know its size and hash) and uploads it.
func (s *Server) putEncrypted(ctx context.Context, d offsite.Dest, k *offsite.Keys, name string, r io.Reader) (int64, error) {
	tmp, err := os.CreateTemp(filepath.Join(s.blobs.root, "tmp"), "enc-*")
	if err != nil {
		return 0, err
	}
	defer func() { tmp.Close(); os.Remove(tmp.Name()) }()
	h := sha256.New()
	if err := k.Encrypt(io.MultiWriter(tmp, h), r, name); err != nil {
		return 0, err
	}
	size, err := tmp.Seek(0, io.SeekCurrent)
	if err != nil {
		return 0, err
	}
	return size, d.Put(ctx, name, tmp, size, hex.EncodeToString(h.Sum(nil)))
}

// fetchBlob downloads, decrypts and stores one backup blob, verifying its hash.
func (s *Server) fetchBlob(ctx context.Context, d offsite.Dest, k *offsite.Keys, sha string) error {
	name := k.BlobName(sha)
	rc, err := d.Get(ctx, name)
	if err != nil {
		return err
	}
	defer rc.Close()
	pr, pw := io.Pipe()
	go func() { pw.CloseWithError(k.Decrypt(pw, rc, name)) }()
	_, _, err = s.blobs.Put(pr, sha, 1<<40)
	pr.CloseWithError(err)
	return err
}

// verifyBlob downloads and decrypts one blob and checks its content hash,
// without keeping it.
func verifyBlob(ctx context.Context, d offsite.Dest, k *offsite.Keys, sha string) error {
	name := k.BlobName(sha)
	rc, err := d.Get(ctx, name)
	if err != nil {
		return err
	}
	defer rc.Close()
	h := sha256.New()
	if err := k.Decrypt(h, rc, name); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != sha {
		return offsite.ErrCorrupt
	}
	return nil
}

// manifest describes the off-site copy. Snapshots are the backups this server
// had at sync time. Removed are backups that are gone here (removed by cleanup,
// or because a new server took over) and stay off-site for KeepDays. So the
// newest manifest alone says everything that must be kept off-site.
type manifest struct {
	Version   int           `json:"version"`
	CreatedAt int64         `json:"createdAt"`
	Snapshots []Snapshot    `json:"snapshots"`
	Removed   []removedSnap `json:"removed,omitempty"`
	// Projects are the project-folder backups whose files are off-site.
	Projects []ProjectSnapshot `json:"projects,omitempty"`
	// Envs are the agent-environment backups whose files are off-site.
	Envs []EnvSnapshot `json:"envs,omitempty"`
}

type removedSnap struct {
	Snapshot
	RemovedAt int64 `json:"removedAt"`
}

func (m *manifest) all() []Snapshot {
	out := append([]Snapshot(nil), m.Snapshots...)
	for _, r := range m.Removed {
		out = append(out, r.Snapshot)
	}
	return out
}

type remoteManifest struct {
	name string
	at   int64
}

// keepManifestCount older manifests are kept besides the newest, in case the
// newest is ever damaged.
const keepManifestCount = 3

func manifestName(at int64) string { return fmt.Sprintf("manifests/%013d.cacx", at) }

// listManifests returns the manifests at the destination, newest first.
func listManifests(ctx context.Context, d offsite.Dest) ([]remoteManifest, error) {
	objs, err := d.List(ctx, "manifests/")
	if err != nil {
		return nil, err
	}
	var out []remoteManifest
	for _, o := range objs {
		base := strings.TrimSuffix(strings.TrimPrefix(o.Name, "manifests/"), ".cacx")
		at, err := strconv.ParseInt(base, 10, 64)
		if err != nil || !strings.HasSuffix(o.Name, ".cacx") {
			continue
		}
		out = append(out, remoteManifest{name: o.Name, at: at})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].at > out[j].at })
	return out, nil
}

func readManifest(ctx context.Context, d offsite.Dest, k *offsite.Keys, name string) (*manifest, error) {
	rc, err := d.Get(ctx, name)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	pr, pw := io.Pipe()
	go func() { pw.CloseWithError(k.Decrypt(pw, io.LimitReader(rc, 1<<30), name)) }()
	var m manifest
	err = json.NewDecoder(pr).Decode(&m)
	pr.CloseWithError(errors.New("done"))
	if err != nil {
		return nil, fmt.Errorf("manifest %s: %w", name, err)
	}
	return &m, nil
}

// newestManifest reads the newest manifest that can be read.
func newestManifest(ctx context.Context, d offsite.Dest, k *offsite.Keys) (*manifest, error) {
	list, err := listManifests(ctx, d)
	if err != nil {
		return nil, err
	}
	var firstErr error
	for _, rm := range list {
		m, err := readManifest(ctx, d, k, rm.name)
		if err == nil {
			return m, nil
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	return nil, firstErr // nil, nil when there is none yet
}

// nextManifest builds this sync's manifest from the local snapshots that are
// off-site and the previous manifest: whatever the previous one held that is
// gone here is carried along as removed, until it is keepDays old.
func nextManifest(prev *manifest, current []Snapshot, keepDays int, now time.Time) manifest {
	m := manifest{Version: 1, CreatedAt: now.UnixMilli(), Snapshots: current}
	have := map[string]bool{}
	for _, x := range current {
		have[x.ID] = true
	}
	if prev == nil {
		return m
	}
	at := now.UnixMilli()
	cutoff := now.AddDate(0, 0, -keepDays).UnixMilli()
	for _, x := range prev.Snapshots {
		if !have[x.ID] {
			have[x.ID] = true
			m.Removed = append(m.Removed, removedSnap{Snapshot: x, RemovedAt: at})
		}
	}
	for _, r := range prev.Removed {
		if !have[r.ID] && r.RemovedAt >= cutoff {
			have[r.ID] = true
			m.Removed = append(m.Removed, r)
		}
	}
	return m
}

func sessKey(x Snapshot) string { return x.DeviceID + "|" + x.Tool + "|" + x.SessionID }

// remoteOnly lists, for each session in the manifest that has no backup on
// this server, its newest snapshot.
func remoteOnly(local []Snapshot, m *manifest) []Snapshot {
	if m == nil {
		return nil
	}
	have := map[string]bool{}
	for _, x := range local {
		have[sessKey(x)] = true
	}
	best := map[string]Snapshot{}
	for _, x := range m.all() {
		k := sessKey(x)
		if have[k] {
			continue
		}
		if b, ok := best[k]; !ok || x.CreatedAt > b.CreatedAt {
			best[k] = x
		}
	}
	out := make([]Snapshot, 0, len(best))
	for _, x := range best {
		out = append(out, x)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out
}

// ---------- jobs ----------

type offsiteSession struct {
	cfg  OffsiteConfig
	dest offsite.Dest
	keys *offsite.Keys
	hdr  offsite.Header
}

func (s *Server) openOffsite(ctx context.Context) (*offsiteSession, error) {
	c, ok := s.offsiteConfig()
	if !ok {
		return nil, errors.New("the off-site copy isn't set up")
	}
	k, h, err := s.offsiteKeys()
	if err != nil {
		return nil, err
	}
	d, err := s.offsiteDest(c)
	if err != nil {
		return nil, err
	}
	remote, found, err := getHeader(ctx, d)
	if err != nil {
		return nil, fmt.Errorf("can't reach %s: %w", d.Describe(), err)
	}
	if !found {
		// The destination was emptied (or the folder re-mounted empty): start over there.
		b, _ := json.Marshal(h)
		if err := putBytes(ctx, d, offsite.HeaderName, b); err != nil {
			return nil, err
		}
	} else if !remote.Matches(k) {
		return nil, errors.New("this destination now holds an off-site copy made with a different passphrase; connect again to choose")
	}
	return &offsiteSession{cfg: c, dest: d, keys: k, hdr: h}, nil
}

// StartOffsiteSync uploads new backups and a fresh manifest.
func (r *jobRunner) StartOffsiteSync(reason string) (*Job, error) {
	if _, ok := r.s.offsiteConfig(); !ok {
		return nil, errors.New("the off-site copy isn't set up")
	}
	if !r.offsiteMu.TryLock() {
		return nil, errors.New("an off-site sync is already running")
	}
	r.s.store.SetSetting(keyOffsiteLast, fmt.Sprint(now()))
	title := "Off-site copy"
	if reason == "scheduled" {
		title = "Scheduled off-site copy"
	}
	j := r.newJob("offsite", title, map[string]string{"reason": reason})
	reply := j.clone() // the goroutine below keeps changing j
	go func() {
		defer r.offsiteMu.Unlock()
		r.runOffsiteSync(j)
	}()
	return reply, nil
}

func (r *jobRunner) runOffsiteSync(j *Job) {
	s := r.s
	ctx := context.Background()
	start := time.Now()
	j.Status = "running"
	r.save(j)
	st := OffsiteStatus{LastAt: now()}
	fail := func(err error) {
		prev := s.offsiteStatus()
		prev.LastAt, prev.OK, prev.Error = st.LastAt, false, err.Error()
		s.saveOffsiteStatus(prev)
		r.fail(j, err)
	}
	o, err := s.openOffsite(ctx)
	if err != nil {
		fail(err)
		return
	}
	r.logf(j, "info", "Destination: %s", o.dest.Describe())

	snaps, err := s.store.Snapshots("ORDER BY created_at")
	if err != nil {
		fail(err)
		return
	}
	projects, err := s.store.ProjectSnapshots("ORDER BY created_at")
	if err != nil {
		fail(err)
		return
	}
	envs, err := s.store.EnvSnapshots("ORDER BY created_at")
	if err != nil {
		fail(err)
		return
	}
	// Project-folder and environment files upload exactly like session backups.
	uploads := append([]Snapshot(nil), snaps...)
	for _, p := range projects {
		uploads = append(uploads, Snapshot{BlobSha: p.BlobSha, SizeBytes: p.SizeBytes, ProjectPath: p.ProjectPath + " (folder)"})
	}
	for _, e := range envs {
		uploads = append(uploads, Snapshot{BlobSha: e.BlobSha, SizeBytes: e.SizeBytes, ProjectPath: e.Root + " (" + toolName(e.Tool) + " environment on " + e.DeviceName + ")"})
	}
	objs, err := o.dest.List(ctx, "blobs/")
	if err != nil {
		fail(fmt.Errorf("listing the destination: %w", err))
		return
	}
	remote := map[string]int64{}
	for _, x := range objs {
		remote[x.Name] = x.Size
	}
	// The previous manifest must be readable: the new one carries over what
	// it lists, so writing without it could forget backups kept off-site.
	mlist, err := listManifests(ctx, o.dest)
	if err != nil {
		fail(fmt.Errorf("listing the destination: %w", err))
		return
	}
	var prev *manifest
	if len(mlist) > 0 {
		if prev, err = readManifest(ctx, o.dest, o.keys, mlist[0].name); err != nil {
			fail(fmt.Errorf("the newest off-site manifest can't be read (%v); nothing was changed off-site", err))
			return
		}
	}

	// Upload every blob the destination lacks (or holds at the wrong size).
	var todo []Snapshot
	sizeOf := map[string]int64{}
	queued := map[string]bool{}
	for _, x := range uploads {
		sizeOf[x.BlobSha] = x.SizeBytes
		name := o.keys.BlobName(x.BlobSha)
		if sz, ok := remote[name]; ok && sz == offsite.EncryptedSize(x.SizeBytes) {
			continue
		}
		if !queued[x.BlobSha] {
			queued[x.BlobSha] = true
			todo = append(todo, x)
		}
	}
	var todoBytes int64
	for _, x := range todo {
		todoBytes += x.SizeBytes
	}
	j.Total = len(todo) + 1
	r.save(j)
	if len(todo) > 0 {
		r.logf(j, "info", "Encrypting and uploading %d backup file(s), %s", len(todo), human(todoBytes))
	} else {
		r.logf(j, "info", "Every backup is already off-site")
	}
	failed := 0
	for i, x := range todo {
		p, _ := s.blobs.Path(x.BlobSha)
		f, err := os.Open(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue // removed by cleanup meanwhile
		}
		if err != nil {
			failed++
			r.logf(j, "error", "%s: %v", short(x.ProjectPath), err)
			continue
		}
		name := o.keys.BlobName(x.BlobSha)
		size, err := s.putEncrypted(ctx, o.dest, o.keys, name, f)
		f.Close()
		if err != nil {
			failed++
			r.logf(j, "error", "%s: %v", short(x.ProjectPath), err)
			if failed >= 3 && failed > i/2 {
				fail(fmt.Errorf("uploads keep failing, stopping: %w", err))
				return
			}
			continue
		}
		remote[name] = size
		st.Uploaded++
		st.UploadedBytes += x.SizeBytes
		j.Progress = i + 1
		if i%5 == 0 || i == len(todo)-1 {
			r.save(j)
		}
	}

	// The manifest lists every snapshot whose file is now off-site, plus the
	// removed ones still within KeepDays.
	var current []Snapshot
	for _, x := range snaps {
		if _, ok := remote[o.keys.BlobName(x.BlobSha)]; ok {
			current = append(current, x)
		}
	}
	m := nextManifest(prev, current, o.cfg.KeepDays, time.Now())
	var pcur []ProjectSnapshot
	for _, p := range projects {
		if _, ok := remote[o.keys.BlobName(p.BlobSha)]; ok {
			pcur = append(pcur, p)
		}
	}
	m.Projects = nextManifestProjects(prev, pcur, o.cfg.KeepDays, time.Now())
	var ecur []EnvSnapshot
	for _, e := range envs {
		if _, ok := remote[o.keys.BlobName(e.BlobSha)]; ok {
			ecur = append(ecur, e)
		}
	}
	m.Envs = nextManifestEnvs(prev, ecur, o.cfg.KeepDays, time.Now())
	mb, _ := json.Marshal(m)
	if _, err := s.putEncrypted(ctx, o.dest, o.keys, manifestName(m.CreatedAt), strings.NewReader(string(mb))); err != nil {
		fail(fmt.Errorf("writing the manifest: %w", err))
		return
	}
	j.Progress = j.Total
	r.save(j)

	// Old manifests, and files no kept manifest uses.
	all := append([]remoteManifest{{name: manifestName(m.CreatedAt), at: m.CreatedAt}}, mlist...)
	keep, drop := all[:min(len(all), 1+keepManifestCount)], all[min(len(all), 1+keepManifestCount):]
	used := map[string]bool{}
	for _, x := range m.all() {
		used[o.keys.BlobName(x.BlobSha)] = true
	}
	for _, p := range m.Projects {
		used[o.keys.BlobName(p.BlobSha)] = true
	}
	for _, e := range m.Envs {
		used[o.keys.BlobName(e.BlobSha)] = true
	}
	readable := true
	for _, rm := range keep[1:] {
		old, err := readManifest(ctx, o.dest, o.keys, rm.name)
		if err != nil {
			readable = false
			r.logf(j, "warn", "Can't read %s (%v); nothing is removed off-site this time", rm.name, err)
			continue
		}
		for _, x := range old.all() {
			used[o.keys.BlobName(x.BlobSha)] = true
		}
		for _, p := range old.Projects {
			used[o.keys.BlobName(p.BlobSha)] = true
		}
		for _, e := range old.Envs {
			used[o.keys.BlobName(e.BlobSha)] = true
		}
	}
	if readable {
		for _, rm := range drop {
			o.dest.Delete(ctx, rm.name)
		}
		for name := range remote {
			if !used[name] && len(name) == len("blobs/")+64 {
				if o.dest.Delete(ctx, name) == nil {
					delete(remote, name)
					st.Removed++
				}
			}
		}
	}

	// Spot-check: decrypt two random files that were already there.
	var older []string
	for _, x := range m.Snapshots {
		if !queued[x.BlobSha] {
			older = append(older, x.BlobSha)
		}
	}
	mrand.Shuffle(len(older), func(i, j int) { older[i], older[j] = older[j], older[i] })
	seen := map[string]bool{}
	for _, sha := range older {
		if st.Verified >= 2 || seen[sha] {
			continue
		}
		seen[sha] = true
		if err := verifyBlob(ctx, o.dest, o.keys, sha); err != nil {
			fail(fmt.Errorf("a stored backup failed its check (%v): the destination may be damaged", err))
			return
		}
		st.Verified++
	}

	sessions := map[string]bool{}
	for _, x := range m.Snapshots {
		sessions[sessKey(x)] = true
	}
	st.Snapshots, st.Sessions, st.Manifests = len(m.Snapshots), len(sessions), len(keep)
	st.Objects = len(remote)
	for _, sz := range remote {
		st.Bytes += sz
	}
	st.Retired = len(m.Removed)
	ro := remoteOnly(snaps, &m)
	st.RemoteOnly = len(ro)
	for _, x := range ro {
		st.RemoteOnlyBytes += x.SizeBytes
	}
	st.OK = failed == 0
	if failed > 0 {
		st.Error = fmt.Sprintf("%d file(s) failed to upload; they'll be retried next time", failed)
	}
	s.saveOffsiteStatus(st)

	res, _ := json.Marshal(st)
	j.Result = res
	if failed > 0 {
		j.Status = "partial"
		j.Error = st.Error
	} else {
		j.Status = "done"
	}
	r.logf(j, "info", "Uploaded %d file(s) (%s); off-site now holds %d backup(s) of %d session(s), %s in %d file(s)",
		st.Uploaded, human(st.UploadedBytes), st.Snapshots, st.Sessions, human(st.Bytes), st.Objects)
	if st.Removed > 0 {
		r.logf(j, "info", "Removed %d off-site file(s) that no backup needs any more (kept %d days after leaving this server)", st.Removed, o.cfg.KeepDays)
	}
	if st.Verified > 0 {
		r.logf(j, "info", "Checked %d stored backup(s) at random: they decrypt and match", st.Verified)
	}
	if st.RemoteOnly > 0 {
		r.logf(j, "warn", "%d session(s) exist only in the off-site copy; use “Bring back” to restore them here", st.RemoteOnly)
	}
	r.logf(j, "info", "Finished in %s", time.Since(start).Round(time.Second))
}

// StartOffsiteRestore brings back sessions that exist only off-site.
func (r *jobRunner) StartOffsiteRestore() (*Job, error) {
	if _, ok := r.s.offsiteConfig(); !ok {
		return nil, errors.New("the off-site copy isn't set up")
	}
	if !r.offsiteMu.TryLock() {
		return nil, errors.New("an off-site sync is running; try again when it finishes")
	}
	j := r.newJob("offsite-restore", "Bring back backups from off-site", map[string]string{})
	reply := j.clone() // the goroutine below keeps changing j
	go func() {
		r.runOffsiteRestore(j)
		r.offsiteMu.Unlock()
		// Record the restored backups as current in the off-site index.
		if j.Status == "done" && j.Progress > 0 {
			r.StartOffsiteSync("after-restore")
		}
	}()
	return reply, nil
}

func (r *jobRunner) runOffsiteRestore(j *Job) {
	s := r.s
	ctx := context.Background()
	j.Status = "running"
	r.save(j)
	o, err := s.openOffsite(ctx)
	if err != nil {
		r.fail(j, err)
		return
	}
	m, err := newestManifest(ctx, o.dest, o.keys)
	if err != nil {
		r.fail(j, err)
		return
	}
	local, err := s.store.Snapshots("")
	if err != nil {
		r.fail(j, err)
		return
	}
	todo := remoteOnly(local, m)
	ptodo := s.remoteOnlyProjects(m)
	etodo := s.remoteOnlyEnvs(m)
	j.Total = len(todo) + len(ptodo) + len(etodo)
	r.save(j)
	pgot := 0
	for _, p := range ptodo {
		if !s.blobs.Has(p.BlobSha) {
			if err := s.fetchBlob(ctx, o.dest, o.keys, p.BlobSha); err != nil {
				r.logf(j, "error", "folder %s on %s: %v", short(p.ProjectPath), p.DeviceName, err)
				continue
			}
		}
		p.Reason, p.RemovedAt = "offsite", 0
		if err := s.store.AddProjectSnapshot(p); err == nil {
			pgot++
		}
		j.Progress++
		r.save(j)
	}
	if pgot > 0 {
		r.logf(j, "info", "Brought back the newest backup of %d project folder(s)", pgot)
	}
	egot := 0
	for _, e := range etodo {
		if !s.blobs.Has(e.BlobSha) {
			if err := s.fetchBlob(ctx, o.dest, o.keys, e.BlobSha); err != nil {
				r.logf(j, "error", "%s environment on %s: %v", toolName(e.Tool), e.DeviceName, err)
				continue
			}
		}
		e.Reason, e.RemovedAt = "offsite", 0
		if err := s.store.AddEnvSnapshot(e); err == nil {
			egot++
		}
		j.Progress++
		r.save(j)
	}
	if egot > 0 {
		r.logf(j, "info", "Brought back the newest environment backup of %d tool(s)", egot)
	}
	pgot += egot
	if len(todo) == 0 {
		j.Status = "done"
		r.logf(j, "info", "Every session in the off-site copy already has a backup on this server")
		return
	}
	r.logf(j, "info", "Downloading and decrypting the newest backup of %d session(s)", len(todo))
	got, failed := 0, 0
	var gotBytes int64
	for i, x := range todo {
		if !s.blobs.Has(x.BlobSha) {
			if err := s.fetchBlob(ctx, o.dest, o.keys, x.BlobSha); err != nil {
				failed++
				r.logf(j, "error", "%s on %s: %v", short(x.ProjectPath), x.DeviceName, err)
				continue
			}
		}
		if _, err := s.store.Snapshot(x.ID); err != nil {
			x.Reason = "offsite"
			if err := s.store.AddSnapshot(x); err != nil {
				failed++
				r.logf(j, "error", "%s: %v", short(x.ProjectPath), err)
				continue
			}
		}
		got++
		gotBytes += x.SizeBytes
		j.Progress = pgot + i + 1
		r.save(j)
	}
	s.index.Kick()
	st := s.offsiteStatus()
	st.RemoteOnly, st.RemoteOnlyBytes = failed, 0
	s.saveOffsiteStatus(st)
	res, _ := json.Marshal(map[string]any{"restored": got, "bytes": gotBytes, "failed": failed})
	j.Result = res
	if failed > 0 {
		j.Status = "partial"
		j.Error = fmt.Sprintf("%d session(s) could not be brought back", failed)
	} else {
		j.Status = "done"
	}
	r.logf(j, "info", "Brought back %d session(s), %s, each checked against its hash. Restore them to any device from Backups.", got, human(gotBytes))
	s.events.Publish(Event{Type: "snapshots"})
	s.events.Publish(Event{Type: "sessions"})
}

// remoteOnlyProjects lists, for each project folder in the manifest that has
// no backup on this server, its newest backup.
func (s *Server) remoteOnlyProjects(m *manifest) []ProjectSnapshot {
	if m == nil {
		return nil
	}
	best := map[string]ProjectSnapshot{}
	for _, p := range m.Projects {
		k := p.DeviceID + "|" + p.ProjectPath
		if _, ok := s.store.LatestProjectSnapshot(p.DeviceID, p.ProjectPath); ok {
			continue
		}
		if b, ok := best[k]; !ok || p.CreatedAt > b.CreatedAt {
			best[k] = p
		}
	}
	out := make([]ProjectSnapshot, 0, len(best))
	for _, p := range best {
		out = append(out, p)
	}
	return out
}

func (s *Server) offsiteDue() bool {
	c, ok := s.offsiteConfig()
	if !ok || !c.Enabled {
		return false
	}
	var last int64
	fmt.Sscan(s.store.Setting(keyOffsiteLast, "0"), &last)
	return time.Since(time.UnixMilli(last)) > time.Duration(c.EveryHours)*time.Hour
}

// ---------- HTTP ----------

func (s *Server) publicOffsite(c OffsiteConfig, ok bool) map[string]any {
	out := map[string]any{"configured": ok}
	hasSecret := c.SecretKey != ""
	c.SecretKey = ""
	if ok {
		out["config"] = c
		out["hasSecret"] = hasSecret
		var last int64
		fmt.Sscan(s.store.Setting(keyOffsiteLast, "0"), &last)
		out["lastRun"] = last
		if c.Enabled {
			out["nextAt"] = max(last+int64(c.EveryHours)*3600_000, now())
		}
		if c.Kind == "folder" {
			if p, err := s.folderPath(c.Folder); err == nil {
				out["path"] = p
				out["sameDisk"] = sameDevice(p, s.cfg.DataDir)
			}
		}
	}
	out["status"] = s.offsiteStatus()
	root := map[string]any{"path": s.cfg.OffsiteRoot}
	if st, err := os.Stat(s.cfg.OffsiteRoot); err == nil && st.IsDir() {
		root["available"] = true
		root["sameDisk"] = sameDevice(s.cfg.OffsiteRoot, s.cfg.DataDir)
	}
	out["folderRoot"] = root
	return out
}

func (s *Server) handleOffsite(w http.ResponseWriter, r *http.Request) {
	c, ok := s.offsiteConfig()
	writeJSON(w, 200, s.publicOffsite(c, ok))
}

// incoming fills in the stored secret when the form leaves it blank.
func (s *Server) incoming(c OffsiteConfig) OffsiteConfig {
	c.defaults()
	if old, ok := s.offsiteConfig(); ok && c.SecretKey == "" && old.Kind == c.Kind && old.AccessKey == c.AccessKey {
		c.SecretKey = old.SecretKey
	}
	return c
}

func (s *Server) handleOffsiteTest(w http.ResponseWriter, r *http.Request) {
	var c OffsiteConfig
	if err := readJSON(r, &c); err != nil {
		writeErr(w, 400, err)
		return
	}
	c = s.incoming(c)
	d, err := s.offsiteDest(c)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	if err := probe(ctx, d); err != nil {
		writeErr(w, 400, err)
		return
	}
	h, found, err := getHeader(ctx, d)
	if err != nil {
		writeErr(w, 400, fmt.Errorf("there's a %s file there but it can't be read: %w", offsite.HeaderName, err))
		return
	}
	out := map[string]any{"ok": true, "describe": d.Describe(), "existing": found}
	if found {
		out["createdAt"] = h.CreatedAt
		if k, _, err := s.offsiteKeys(); err == nil && h.Matches(k) {
			out["sameKey"] = true // this server already holds the key
		}
	}
	if f, ok := d.(offsite.Folder); ok {
		out["sameDisk"] = sameDevice(f.Root, s.cfg.DataDir)
	}
	writeJSON(w, 200, out)
}

func (s *Server) handleOffsiteConnect(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Config     OffsiteConfig `json:"config"`
		Passphrase string        `json:"passphrase"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, 400, err)
		return
	}
	c := s.incoming(req.Config)
	if err := c.validateSchedule(); err != nil {
		writeErr(w, 400, err)
		return
	}
	d, err := s.offsiteDest(c)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	h, found, err := getHeader(ctx, d)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	var k *offsite.Keys
	switch {
	case found && req.Passphrase == "":
		// Changing settings only: the saved key must open this destination.
		sk, _, kerr := s.offsiteKeys()
		if kerr != nil || !h.Matches(sk) {
			writeErr(w, 400, errors.New("enter the passphrase of the off-site copy at this destination"))
			return
		}
		k = sk
	case found:
		if k, err = h.Unlock(req.Passphrase); err != nil {
			writeErr(w, 400, err)
			return
		}
	default:
		if h, k, err = offsite.NewHeader(req.Passphrase); err != nil {
			writeErr(w, 400, err)
			return
		}
		b, _ := json.Marshal(h)
		if err := putBytes(ctx, d, offsite.HeaderName, b); err != nil {
			writeErr(w, 400, fmt.Errorf("writing to the destination failed: %w", err))
			return
		}
	}
	hb, _ := json.Marshal(h)
	c.Enabled = true
	cb, _ := json.Marshal(c)
	old := s.store.Setting(keyOffsiteKey, "")
	newKey := base64.StdEncoding.EncodeToString(k.Master)
	for _, kv := range [][2]string{{keyOffsiteConfig, string(cb)}, {keyOffsiteKey, newKey}, {keyOffsiteHeader, string(hb)}} {
		if err := s.store.SetSetting(kv[0], kv[1]); err != nil {
			writeErr(w, 500, err)
			return
		}
	}
	if old != newKey {
		s.saveOffsiteStatus(OffsiteStatus{})
	}
	// Sync now: for a new copy this uploads everything; for an existing one it
	// finds out what is there (and what this server is missing).
	j, _ := s.jobs.StartOffsiteSync("connected")
	out := s.publicOffsite(c, true)
	if j != nil {
		out["job"] = j
	}
	writeJSON(w, 200, out)
}

func (s *Server) handleOffsiteSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled    bool `json:"enabled"`
		EveryHours int  `json:"everyHours"`
		KeepDays   int  `json:"keepDays"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, 400, err)
		return
	}
	c, ok := s.offsiteConfig()
	if !ok {
		writeErr(w, 409, errors.New("set up the off-site copy first"))
		return
	}
	c.Enabled, c.EveryHours, c.KeepDays = req.Enabled, req.EveryHours, req.KeepDays
	if err := c.validateSchedule(); err != nil {
		writeErr(w, 400, err)
		return
	}
	b, _ := json.Marshal(c)
	if err := s.store.SetSetting(keyOffsiteConfig, string(b)); err != nil {
		writeErr(w, 500, err)
		return
	}
	s.events.Publish(Event{Type: "offsite"})
	writeJSON(w, 200, s.publicOffsite(c, true))
}

func (s *Server) handleOffsiteSync(w http.ResponseWriter, r *http.Request) {
	j, err := s.jobs.StartOffsiteSync("manual")
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	writeJSON(w, 202, j)
}

func (s *Server) handleOffsiteRestore(w http.ResponseWriter, r *http.Request) {
	j, err := s.jobs.StartOffsiteRestore()
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	writeJSON(w, 202, j)
}

func (s *Server) handleOffsiteDisconnect(w http.ResponseWriter, r *http.Request) {
	if !s.jobs.offsiteMu.TryLock() {
		writeErr(w, 409, errors.New("wait for the running off-site job to finish"))
		return
	}
	defer s.jobs.offsiteMu.Unlock()
	if _, err := s.store.db.Exec(`DELETE FROM settings WHERE key IN (?,?,?,?,?)`, keyOffsiteConfig, keyOffsiteKey, keyOffsiteHeader, keyOffsiteStatus, keyOffsiteLast); err != nil {
		writeErr(w, 500, err)
		return
	}
	s.events.Publish(Event{Type: "offsite"})
	writeJSON(w, 200, s.publicOffsite(OffsiteConfig{}, false))
}
