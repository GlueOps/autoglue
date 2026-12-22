package bg

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/glueops/autoglue/internal/handlers/dto"
	"github.com/glueops/autoglue/internal/models"
	"github.com/glueops/autoglue/internal/openbao"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"golang.org/x/crypto/ssh"
)

const testEnrollToken = "enroll-tok-123"

type remoteExec struct{ cmd, stdin string }

// recordingSSHD records every command with its stdin. Commands containing
// failOn exit 1.
type recordingSSHD struct {
	mu    sync.Mutex
	execs []remoteExec
}

func (r *recordingSSHD) all() []remoteExec {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]remoteExec(nil), r.execs...)
}

func startRecordingSSHD(t *testing.T, failOn string) *recordingSSHD {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	usePort(t, strconv.Itoa(ln.Addr().(*net.TCPAddr).Port))

	r := &recordingSSHD{}
	session := func(nc ssh.NewChannel) {
		ch, reqs, err := nc.Accept()
		if err != nil {
			return
		}
		defer func() { _ = ch.Close() }()
		for req := range reqs {
			_ = req.Reply(req.Type == "exec", nil)
			if req.Type != "exec" {
				continue
			}
			var p struct{ Command string }
			_ = ssh.Unmarshal(req.Payload, &p)
			in, _ := io.ReadAll(ch)
			r.mu.Lock()
			r.execs = append(r.execs, remoteExec{p.Command, string(in)})
			r.mu.Unlock()
			var status uint32
			if failOn != "" && strings.Contains(p.Command, failOn) {
				status = 1
			}
			_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ S uint32 }{status}))
			return
		}
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				_, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(reqs)
				for nc := range chans {
					go session(nc)
				}
			}()
		}
	}()
	return r
}

func testEnroller(t *testing.T, status int) *WazuhEnroller {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			_, _ = w.Write([]byte(`{"auth":{"client_token":"t"}}`))
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"data":{"data":{"token":"` + testEnrollToken + `","manager":"siem.example.com","port":"1234"}}}`))
	}))
	t.Cleanup(srv.Close)
	return NewWazuhEnroller(openbao.New(openbao.Config{Addr: srv.URL, AppRoleMount: "approle"}), WazuhConfig{
		SecretPath: "secret/data/x", ManagerAddress: "siem.example.com", ManagerPort: "1234",
		AgentVersion: "1.2.3", AgentSHA256: "abc",
	})
}

// bootstrap runs one bastion bootstrap and returns its transcript.
func bootstrap(t *testing.T, f bastionFixture, w *WazuhEnroller) string {
	t.Helper()
	worker := &BastionBootstrapWorker{db: f.db, wazuh: w}
	if err := worker.Work(context.Background(), &river.Job[BastionBootstrapArgs]{
		JobRow: &rivertype.JobRow{ID: time.Now().UnixNano(), CreatedAt: time.Now(), Metadata: []byte(`{}`)},
		Args:   BastionBootstrapArgs{ServerID: f.server.ID},
	}); err != nil {
		t.Fatalf("Work: %v", err)
	}
	var chunks []string
	if err := f.db.Model(&models.JobLog{}).Where("subject_id = ?", f.server.ID).Pluck("chunk", &chunks).Error; err != nil {
		t.Fatal(err)
	}
	return strings.Join(chunks, "")
}

func TestBastionBootstrapEnrollsIntoWazuh(t *testing.T) {
	f := newBastionFixture(t)
	sshd := startRecordingSSHD(t, "")
	logs := bootstrap(t, f, testEnroller(t, 200))

	if got := f.status(t); got != "ready" {
		t.Fatalf("status = %q", got)
	}
	execs := sshd.all()
	if len(execs) != 3 {
		t.Fatalf("got %d commands, want bootstrap, deliver, enroll", len(execs))
	}
	if execs[1].stdin != wazuhEnrollScript {
		t.Error("delivered script differs from the embedded one")
	}
	var creds wazuhEnrollment
	if err := json.Unmarshal([]byte(execs[2].stdin), &creds); err != nil || creds.Token != testEnrollToken || creds.Port != "1234" ||
		creds.AgentVersion != "1.2.3" || creds.AgentSHA256 != "abc" {
		t.Errorf("enroll stdin: creds decoded wrongly, err = %v", err)
	}
	for _, e := range execs {
		if strings.Contains(e.cmd, testEnrollToken) {
			t.Error("token is on a command line")
		}
	}
	if strings.Contains(logs, testEnrollToken) {
		t.Error("token is in job_logs")
	}
}

func TestBastionBootstrapSurvivesWazuhFailure(t *testing.T) {
	for name, tc := range map[string]struct {
		baoStatus int
		failOn    string
		want      string
	}{
		"openbao down":  {503, "", "could not fetch the wazuh enrollment secret"},
		"script failed": {200, "--credentials-stdin", "wazuh enrollment failed"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newBastionFixture(t)
			startRecordingSSHD(t, tc.failOn)
			logs := bootstrap(t, f, testEnroller(t, tc.baoStatus))
			if got := f.status(t); got != "ready" {
				t.Fatalf("status = %q, want ready", got)
			}
			if !strings.Contains(logs, tc.want) {
				t.Errorf("transcript does not explain the failure: %q", logs)
			}
		})
	}
}

func TestWazuhRejectsUnexpectedManager(t *testing.T) {
	f := newBastionFixture(t)
	sshd := startRecordingSSHD(t, "")
	w := testEnroller(t, 200)
	w.cfg.ManagerAddress = "other.example.com"
	logs := bootstrap(t, f, w)
	if got := f.status(t); got != "ready" {
		t.Fatalf("status = %q, want ready", got)
	}
	if n := len(sshd.all()); n != 1 {
		t.Errorf("got %d commands, want only the bootstrap", n)
	}
	if !strings.Contains(logs, "do not match") {
		t.Errorf("transcript does not explain the mismatch: %q", logs)
	}
}

func TestClusterPayloadShape(t *testing.T) {
	marshal := func(w *wazuhEnrollment) map[string]any {
		b, err := json.Marshal(clusterPayload{ClusterResponse: dto.ClusterResponse{Name: "c1"}, Wazuh: w})
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	m := marshal(&wazuhEnrollment{Token: "t", Manager: "m", Port: "1234"})
	if m["name"] != "c1" {
		t.Error("cluster fields must stay at the top level")
	}
	if w, _ := m["wazuh"].(map[string]any); w["token"] != "t" || w["port"] != float64(1234) {
		t.Errorf("wazuh = %v", m["wazuh"])
	}
	if _, ok := marshal(nil)["wazuh"]; ok {
		t.Error("wazuh must be absent without credentials")
	}
}
