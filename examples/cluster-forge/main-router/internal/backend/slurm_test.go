package backend

import (
	"strings"
	"testing"
)

func TestShellQuote(t *testing.T) {
	cases := map[string]string{
		"d00":               "d00",
		"--time=3-00:00:00": "--time=3-00:00:00",
		"a b":               "'a b'",
		"a'b":               `'a'\''b'`,
		"":                  "''",
	}
	for in, want := range cases {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBuildSubmitRemoteCommand(t *testing.T) {
	b := &slurmBackend{sbatchOptions: "--no-kill --cpus-per-task=30 --gres=dcu:4 --mem=105G"}
	got := b.buildSubmitRemoteCommand(SubmitRequest{
		JobName:   "m00",
		NumNodes:  1,
		Partition: "cstdemo",
		TimeLimit: "00:03:00",
		Account:   "cstu0030",
		Command:   "singularity exec /public/home/cstu0030/singularity/scalebox/node-agent.sif entrypoint.sh",
	})

	wantParts := []string{
		`log_dir="$HOME/scalebox/logs"; mkdir -p "$log_dir" && sbatch`,
		"--job-name=m00",
		"--nodes=1",
		"--ntasks-per-node=1",
		"--partition=cstdemo",
		"--time=00:03:00",
		"--account=cstu0030",
		"--no-kill --cpus-per-task=30 --gres=dcu:4 --mem=105G",
		`--output="$log_dir/slurm-%j.out"`,
		`--error="$log_dir/slurm-%j.out"`,
	}
	for _, part := range wantParts {
		if !strings.Contains(got, part) {
			t.Errorf("remote command missing %q:\n%s", part, got)
		}
	}
	if strings.Contains(got, "/public/home/cstu0030") {
		t.Errorf("remote command should use remote $HOME, not a fixed home path:\n%s", got)
	}
	if strings.Index(got, `--output="$log_dir/slurm-%j.out"`) > strings.Index(got, `--error="$log_dir/slurm-%j.out"`) {
		t.Errorf("unexpected output/error option order:\n%s", got)
	}
}

func TestBuildSubmitRemoteCommandWithoutOptions(t *testing.T) {
	b := &slurmBackend{}
	got := b.buildSubmitRemoteCommand(SubmitRequest{JobName: "t00", NumNodes: 2})
	want := `log_dir="$HOME/scalebox/logs"; mkdir -p "$log_dir" && sbatch --job-name=t00 --nodes=2 --ntasks-per-node=1 --output="$log_dir/slurm-%j.out" --error="$log_dir/slurm-%j.out"`
	if got != want {
		t.Errorf("unexpected remote command:\n got: %s\nwant: %s", got, want)
	}
}
