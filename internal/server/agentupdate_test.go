package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/model"
)

// fakeAgent connects like a real agent and answers update requests.
type fakeAgent struct {
	t     *testing.T
	url   string
	token string
	sha   string
	conn  *websocket.Conn
	got   chan model.UpdateRequest
}

func (f *fakeAgent) connect() {
	f.t.Helper()
	c, _, err := websocket.Dial(context.Background(), f.url, &websocket.DialOptions{HTTPHeader: map[string][]string{"Authorization": {"Bearer " + f.token}}})
	if err != nil {
		f.t.Fatal(err)
	}
	f.conn = c
	hello := model.Hello{OS: "linux", Arch: "amd64", Hostname: "box", AgentVersion: "0.1.0", AgentSHA: f.sha}
	b, _ := json.Marshal(model.Envelope{Type: "hello", Payload: mustJSON(hello)})
	c.Write(context.Background(), websocket.MessageText, b)
	go func() {
		for {
			_, data, err := c.Read(context.Background())
			if err != nil {
				return
			}
			var env model.Envelope
			json.Unmarshal(data, &env)
			if env.Type != "request" || env.Op != model.OpUpdate {
				continue
			}
			var req model.UpdateRequest
			json.Unmarshal(env.Payload, &req)
			f.got <- req
			reply, _ := json.Marshal(model.Envelope{Type: "response", ID: env.ID, Payload: mustJSON(model.UpdateResult{Restarting: true, From: f.sha})})
			c.Write(context.Background(), websocket.MessageText, reply)
			// "Restart": drop the connection and come back with the new build.
			time.Sleep(50 * time.Millisecond)
			c.CloseNow()
			f.sha = req.SHA256
			f.connect()
			return
		}
	}()
}

func TestAgentUpdateFlow(t *testing.T) {
	dl := t.TempDir()
	build := []byte("new agent build")
	os.WriteFile(filepath.Join(dl, "cac-agent-linux-amd64"), build, 0o755)
	h := sha256.Sum256(build)
	want := hex.EncodeToString(h[:])

	s := newOffsiteServer(t, t.TempDir())
	s.cfg.DownloadsDir = dl
	hs := httptest.NewServer(s.routes())
	defer hs.Close()
	s.store.CreateEnrollCode("CODE-1", time.Hour)
	s.store.Enroll("CODE-1", "dev1", "tok-1", "box", "box", "linux", "amd64", "/home/u")

	devState := func() Device {
		for _, d := range s.devicesWithState() {
			if d.ID == "dev1" {
				return d
			}
		}
		t.Fatal("no device")
		return Device{}
	}
	f := &fakeAgent{t: t, url: "ws" + strings.TrimPrefix(hs.URL, "http") + "/api/agent/ws", token: "tok-1", sha: strings.Repeat("a", 64), got: make(chan model.UpdateRequest, 1)}
	f.connect()
	for i := 0; i < 100 && devState().Update == ""; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if d := devState(); d.Update != "available" || d.AgentBuild != strings.Repeat("a", 12) {
		t.Fatalf("before: %+v", d)
	}
	if !s.autoUpdateDue() {
		t.Fatal("automatic update should be due")
	}

	if _, err := s.jobs.StartAgentUpdate(nil, "manual"); err != nil {
		t.Fatal(err)
	}
	req := <-f.got
	if req.SHA256 != want || req.Size != int64(len(build)) || req.Path != "/downloads/cac-agent-linux-amd64" {
		t.Fatalf("request %+v", req)
	}
	var j Job
	for i := 0; i < 300; i++ {
		jobs, _ := s.store.Jobs(5)
		if len(jobs) > 0 && jobs[0].Kind == "agent-update" && jobs[0].Status != "running" && jobs[0].Status != "queued" {
			j = jobs[0]
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if j.Status != "done" {
		t.Fatalf("job %s %s %+v", j.Status, j.Error, j.Log)
	}
	if d := devState(); d.Update != "current" {
		t.Fatalf("after: %+v", d)
	}
	if _, err := s.jobs.StartAgentUpdate(nil, "manual"); err == nil {
		t.Fatal("nothing left to update")
	}
	if s.autoUpdateDue() {
		t.Fatal("nothing due")
	}

	// An old agent (no hash) needs a manual reinstall; a blocked one says why.
	s.setAgentState("dev1", model.Hello{})
	if d := devState(); d.Update != "manual" {
		t.Fatalf("old agent: %+v", d)
	}
	s.setAgentState("dev1", model.Hello{AgentSHA: strings.Repeat("b", 64), UpdateBlocked: "updates are turned off"})
	if d := devState(); d.Update != "blocked" || d.UpdateNote == "" {
		t.Fatalf("blocked: %+v", d)
	}
	if _, err := s.jobs.StartAgentUpdate(nil, "manual"); err == nil {
		t.Fatal("blocked agent must not be updated")
	}
}
