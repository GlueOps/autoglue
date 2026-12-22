package bg

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/glueops/autoglue/internal/handlers/dto"
	"github.com/glueops/autoglue/internal/models"
	"github.com/glueops/autoglue/internal/openbao"
	"github.com/glueops/autoglue/internal/utils"
	"github.com/rs/zerolog/log"
	"golang.org/x/crypto/ssh"
	"gorm.io/gorm"
)

// wazuhEnrollScript installs and enrolls the Wazuh agent. It holds no secret:
// it reads the enrollment credentials from stdin.
//
//go:embed scripts/wazuh-agent-enroll.sh
var wazuhEnrollScript string

const (
	wazuhScriptName = "wazuh-agent-enroll.sh"

	// wazuhEnrollTimeout covers a package download, a wait for the dpkg lock
	// and the script's own wait for the agent to register.
	wazuhEnrollTimeout = 12 * time.Minute
)

// WazuhConfig is what a deployment pins about its Wazuh setup.
type WazuhConfig struct {
	// SecretPath is the KV v2 API path of the enrollment secret.
	SecretPath string
	// ManagerAddress and ManagerPort are the manager's enrollment endpoint. An
	// agent takes its manager from the token alone, so the script refuses a
	// token that names a different one.
	ManagerAddress string
	ManagerPort    string
	AgentVersion   string
	AgentSHA256    string
}

// wazuhEnrollment is what the enroll script reads on stdin. Token is the secret
// stored in OpenBao; the rest comes from WazuhConfig.
type wazuhEnrollment struct {
	Token        string `json:"token"`
	Manager      string `json:"manager"`
	Port         string `json:"port"`
	AgentVersion string `json:"agent_version"`
	AgentSHA256  string `json:"agent_sha256"`
}

// clusterPayload is payload.json on the bastion: the cluster, plus what only
// the bastion may see. The enrollment token is kept out of dto.ClusterResponse
// because that type is also what the API returns.
type clusterPayload struct {
	dto.ClusterResponse
	Wazuh *wazuhEnrollment `json:"wazuh,omitempty"`
}

// WazuhEnroller onboards hosts into Wazuh. A nil *WazuhEnroller means OpenBao
// is not configured, and every method is then a no-op.
//
// Nothing here fails the calling job: an OpenBao or Wazuh outage must not block
// cluster operations. Failures go to the job log, and the next cluster action
// tries again.
type WazuhEnroller struct {
	bao *openbao.Client
	cfg WazuhConfig
}

func NewWazuhEnroller(bao *openbao.Client, cfg WazuhConfig) *WazuhEnroller {
	return &WazuhEnroller{bao: bao, cfg: cfg}
}

// credentials returns the current enrollment secret, or nil if there is none to
// be had.
func (w *WazuhEnroller) credentials(ctx context.Context, sink *LogSink) *wazuhEnrollment {
	if w == nil {
		return nil
	}
	var secret struct {
		Token string `json:"token"`
	}
	err := w.bao.ReadKV(ctx, w.cfg.SecretPath, &secret)
	if err == nil && secret.Token == "" {
		err = errors.New("secret has no token")
	}
	if err != nil {
		// Org members can read the job log, and the error names the OpenBao
		// host and secret path, so it only goes to the worker's own log.
		log.Warn().Err(err).Int64("job", sink.jobID).
			Str("subject_type", sink.subject).Str("subject_id", sink.subjectID.String()).
			Msg("[wazuh] could not fetch enrollment secret")
		sink.System("WARNING: could not fetch the wazuh enrollment secret, continuing without it; the worker log has the reason")
		return nil
	}
	return &wazuhEnrollment{
		Token:        secret.Token,
		Manager:      w.cfg.ManagerAddress,
		Port:         w.cfg.ManagerPort,
		AgentVersion: w.cfg.AgentVersion,
		AgentSHA256:  w.cfg.AgentSHA256,
	}
}

// enrollBastion delivers the enroll script to a bastion and runs it. The script
// leaves an already enrolled host alone, so this is safe to call every time.
func (w *WazuhEnroller) enrollBastion(ctx context.Context, db *gorm.DB, s *models.Server, creds *wazuhEnrollment, sink *LogSink) {
	if w == nil || creds == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, wazuhEnrollTimeout)
	defer cancel()

	sink.System("enrolling bastion into wazuh")
	if err := runWazuhEnroll(ctx, db, s, creds, sink); err != nil {
		log.Warn().Err(err).Str("server_id", s.ID.String()).Msg("[wazuh] bastion enrollment failed")
		sink.System("WARNING: wazuh enrollment failed, continuing without it: " + err.Error())
		return
	}
	sink.System("bastion is enrolled in wazuh")
}

func runWazuhEnroll(ctx context.Context, db *gorm.DB, s *models.Server, creds *wazuhEnrollment, out io.Writer) error {
	credsJSON, err := json.Marshal(creds)
	if err != nil {
		return fmt.Errorf("marshal credentials: %w", err)
	}

	client, err := dialServer(ctx, db, s)
	if err != nil {
		return err
	}
	defer func() { _ = client.Close() }()

	const remote = `"$HOME/autoglue/` + wazuhScriptName + `"`

	// Renamed into place, so a dropped connection cannot leave half a script.
	// $$ keeps two jobs on one bastion from sharing a temporary file.
	deliver := `set -eu; mkdir -p "$HOME/autoglue"; tmp=` + remote + `.$$.tmp; ` +
		`cat > "$tmp"; chmod 700 "$tmp"; mv -f "$tmp" ` + remote
	if err := runWithStdin(ctx, client, deliver, wazuhEnrollScript, out); err != nil {
		return fmt.Errorf("deliver script: %w", err)
	}

	// The credentials go over stdin: a command line or environment assignment
	// would be visible in the host's process list.
	if err := runWithStdin(ctx, client, "sudo -n bash "+remote+" --credentials-stdin", string(credsJSON), out); err != nil {
		return fmt.Errorf("run script: %w", err)
	}
	return nil
}

// dialServer opens an SSH connection to a server's public IP. The connection is
// closed when ctx is done.
func dialServer(ctx context.Context, db *gorm.DB, s *models.Server) (*ssh.Client, error) {
	if s.PublicIPAddress == nil || strings.TrimSpace(*s.PublicIPAddress) == "" {
		return nil, errors.New("server missing public ip")
	}
	privKey, err := utils.DecryptForOrg(s.OrganizationID,
		s.SshKey.EncryptedPrivateKey, s.SshKey.PrivateIV, s.SshKey.PrivateTag, db)
	if err != nil {
		return nil, fmt.Errorf("decrypt ssh key: %w", err)
	}
	signer, err := ssh.ParsePrivateKey([]byte(privKey))
	if err != nil {
		return nil, fmt.Errorf("parse private key: %w", err)
	}
	config := &ssh.ClientConfig{
		User:            s.SSHUser,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: makeDBHostKeyCallback(db, s),
		Timeout:         30 * time.Second,
	}

	host := net.JoinHostPort(*s.PublicIPAddress, bastionSSHPort)
	conn, err := (&net.Dialer{Timeout: config.Timeout}).DialContext(ctx, "tcp", host)
	if err != nil {
		return nil, fmt.Errorf("dial: %w", err)
	}
	stop := closeOnDone(ctx, conn)
	_ = conn.SetDeadline(time.Now().Add(config.Timeout))
	c, chans, reqs, err := ssh.NewClientConn(conn, host, config)
	if err != nil {
		stop()
		_ = conn.Close()
		return nil, fmt.Errorf("ssh handshake: %w", stepErr(ctx, err))
	}
	_ = conn.SetDeadline(time.Time{})
	return ssh.NewClient(c, chans, reqs), nil
}

func runWithStdin(ctx context.Context, client *ssh.Client, cmd, stdin string, out io.Writer) error {
	sess, err := client.NewSession()
	if err != nil {
		return fmt.Errorf("session: %w", stepErr(ctx, err))
	}
	defer func() { _ = sess.Close() }()
	sess.Stdin = strings.NewReader(stdin)
	return runSSHStreaming(ctx, sess, cmd, out)
}
