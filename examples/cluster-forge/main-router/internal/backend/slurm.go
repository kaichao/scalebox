package backend

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/kaichao/gopkg/errors"
	"github.com/sirupsen/logrus"
)

// slurmBackend submits jobs through the Slurm login node over SSH.
type slurmBackend struct {
	host          string
	port          string
	user          string
	binDir        string
	sbatchOptions string
	timeout       time.Duration
}

var (
	submittedJobIDRE = regexp.MustCompile(`Submitted batch job\s+(\d+)`)
	scontrolJobRE    = regexp.MustCompile(`JobName=(\S+)`)
)

func newSlurm() (Backend, error) {
	host := strings.TrimSpace(os.Getenv("SLURM_HOST"))
	user := strings.TrimSpace(os.Getenv("SLURM_USER"))
	port := strings.TrimSpace(os.Getenv("SLURM_PORT"))
	if port == "" {
		port = "22"
	}
	if host == "" {
		return nil, errors.E(2, "SLURM_HOST is required for slurm backend")
	}
	if user == "" {
		return nil, errors.E(2, "SLURM_USER is required for slurm backend")
	}

	timeout := 60 * time.Second
	if s := strings.TrimSpace(os.Getenv("SLURM_SSH_TIMEOUT_SECONDS")); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n > 0 {
			timeout = time.Duration(n) * time.Second
		}
	}

	return &slurmBackend{
		host:          host,
		port:          port,
		user:          user,
		binDir:        strings.TrimSpace(os.Getenv("SLURM_BIN_DIR")),
		sbatchOptions: strings.TrimSpace(os.Getenv("SLURM_SBATCH_OPTIONS")),
		timeout:       timeout,
	}, nil
}

func (b *slurmBackend) Name() string { return "slurm" }

func (b *slurmBackend) target() string {
	if strings.Contains(b.host, "@") || b.user == "" {
		return b.host
	}
	return b.user + "@" + b.host
}

func (b *slurmBackend) binPath(name string) string {
	if b.binDir == "" {
		return name
	}
	return filepath.Join(b.binDir, name)
}

func (b *slurmBackend) Submit(ctx context.Context, req SubmitRequest) (SubmitResult, error) {
	if req.JobName == "" {
		return SubmitResult{}, errors.E(1, "job name is required")
	}
	if req.NumNodes <= 0 {
		return SubmitResult{}, errors.E(1, "num-nodes must be positive",
			"num-nodes", req.NumNodes)
	}
	if strings.TrimSpace(req.Command) == "" {
		return SubmitResult{}, errors.E(2, "node launch command is empty")
	}

	remoteCmd := b.buildSubmitRemoteCommand(req)

	script := "#!/bin/bash\n" +
		"srun --exclusive --no-kill --kill-on-bad-exit=0 -v " + req.Command + "\n"

	stdout, stderr, err := b.runSSH(ctx, remoteCmd, []byte(script), b.timeout)
	if strings.TrimSpace(stderr) != "" {
		logrus.Warnf("sbatch stderr: %s", strings.TrimSpace(stderr))
	}
	if err != nil {
		return SubmitResult{}, errors.WrapE(err, 30, "submit slurm job",
			"cluster", req.Cluster, "job-name", req.JobName,
			"command", remoteCmd, "stdout", stdout, "stderr", stderr)
	}

	jobID := ""
	if ss := submittedJobIDRE.FindStringSubmatch(stdout); len(ss) == 2 {
		jobID = ss[1]
	}
	if jobID == "" {
		return SubmitResult{}, errors.E(30, "cannot parse slurm job id",
			"job-name", req.JobName, "stdout", stdout, "stderr", stderr)
	}

	return SubmitResult{
		JobID:    jobID,
		JobName:  req.JobName,
		NumNodes: req.NumNodes,
	}, nil
}

// buildSubmitRemoteCommand builds the remote login-node command for sbatch.
// Slurm job logs go to the submitting user's $HOME/scalebox/logs/slurm-%j.out;
// $HOME is expanded by the remote shell so it follows SLURM_USER instead of
// being hard-coded to one cluster home directory.
func (b *slurmBackend) buildSubmitRemoteCommand(req SubmitRequest) string {
	args := []string{
		"--job-name=" + req.JobName,
		"--nodes=" + strconv.Itoa(req.NumNodes),
		"--ntasks-per-node=1",
	}
	if req.Partition != "" {
		args = append(args, "--partition="+req.Partition)
	}
	if req.TimeLimit != "" {
		args = append(args, "--time="+req.TimeLimit)
	}
	if req.Account != "" {
		args = append(args, "--account="+req.Account)
	}

	remoteParts := make([]string, 0, len(args)+5)
	remoteParts = append(remoteParts, shellQuote(b.binPath("sbatch")))
	for _, a := range args {
		remoteParts = append(remoteParts, shellQuote(a))
	}
	if b.sbatchOptions != "" {
		// trusted option string from the operator environment
		remoteParts = append(remoteParts, b.sbatchOptions)
	}
	remoteParts = append(remoteParts,
		`--output="$log_dir/slurm-%j.out"`,
		`--error="$log_dir/slurm-%j.out"`,
	)
	return `log_dir="$HOME/scalebox/logs"; mkdir -p "$log_dir" && ` + strings.Join(remoteParts, " ")
}

// Cancel cancels a Slurm job by job id (preferred) or by job name.
func (b *slurmBackend) Cancel(ctx context.Context, req CancelRequest) error {
	jobID := strings.TrimSpace(req.JobID)
	jobName := strings.TrimSpace(req.JobName)
	if jobID == "" && jobName == "" {
		return errors.E(1, "job id or job name is required")
	}
	var remoteCmd string
	if jobID != "" {
		remoteCmd = shellQuote(b.binPath("scancel")) + " " + shellQuote(jobID)
	} else {
		remoteCmd = shellQuote(b.binPath("scancel")) + " " + shellQuote("--name="+jobName)
	}
	stdout, stderr, err := b.runSSH(ctx, remoteCmd, nil, b.timeout)
	if strings.TrimSpace(stderr) != "" {
		logrus.Warnf("scancel stderr: %s", strings.TrimSpace(stderr))
	}
	if err != nil {
		return errors.WrapE(err, 30, "cancel slurm job",
			"cluster", req.Cluster, "job-id", jobID, "job-name", jobName,
			"command", remoteCmd, "stdout", stdout, "stderr", stderr)
	}
	return nil
}

func (b *slurmBackend) JobName(ctx context.Context, jobID string) (string, error) {
	if strings.TrimSpace(jobID) == "" {
		return "", errors.E(1, "job id is required")
	}
	remoteCmd := shellQuote(b.binPath("scontrol")) + " show job " + shellQuote(jobID)
	timeout := b.timeout
	if timeout > 20*time.Second {
		timeout = 20 * time.Second
	}
	stdout, stderr, err := b.runSSH(ctx, remoteCmd, nil, timeout)
	if err != nil {
		return "", errors.WrapE(err, 30, "resolve slurm job name",
			"job-id", jobID, "stdout", stdout, "stderr", stderr)
	}
	ss := scontrolJobRE.FindStringSubmatch(stdout)
	if len(ss) != 2 || ss[1] == "" {
		return "", errors.E(30, "cannot parse slurm job name",
			"job-id", jobID, "stdout", stdout, "stderr", stderr)
	}
	return ss[1], nil
}

func (b *slurmBackend) runSSH(ctx context.Context, remoteCmd string, stdin []byte, timeout time.Duration) (string, string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	sshArgs := []string{
		"-p", b.port,
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=10",
		b.target(),
		remoteCmd,
	}
	cmd := exec.CommandContext(ctx, "ssh", sshArgs...)
	if len(stdin) > 0 {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return stdout.String(), stderr.String(), errors.WrapE(ctx.Err(), 40,
			"ssh command timed out", "remote-cmd", remoteCmd,
			"timeout-seconds", int(timeout.Seconds()))
	}
	if err != nil {
		return stdout.String(), stderr.String(), errors.WrapE(err, 30,
			"ssh command failed", "remote-cmd", remoteCmd,
			"stdout", stdout.String(), "stderr", stderr.String())
	}
	return stdout.String(), stderr.String(), nil
}

var safeShellRE = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	if safeShellRE.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
