package backup

import (
	"context"
	"os"
	"path/filepath"
)

const rcloneImage = "rclone/rclone:1.76.0@sha256:7cbeec24a44f206067597c0368be4de90ae19a64d5113c7d1938bd737a81e466"

// publishDeletionLog writes outside restic's snapshot tree. Only mount
// the encrypted export in the runner, never the Hub's keys or dumps.
func (b *Backup) publishDeletionLog(ctx context.Context, r repository) error {
	raw, err := b.DeletionLog(ctx)
	if err != nil {
		return err
	}
	volume, err := b.docker.hubVolume(ctx, b.cfg.StagingDir)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp(b.cfg.StagingDir, "history-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, DeletionLogFile), raw, 0600); err != nil {
		return err
	}
	mounts := []volumeMount{{Volume: volume, Subpath: filepath.Base(dir), Target: "/history", ReadOnly: true}}
	ctx, cancel := context.WithTimeout(ctx, b.cfg.ProbeTimeout)
	defer cancel()
	if s := r.bucket; s != nil {
		// Always PUT the object, even for equal-size ciphertext with
		// matching file timestamps. AWS credentials stay in the environment.
		res, err := b.bucketHistory(ctx, r, mounts, "copyto", "/history/"+DeletionLogFile)
		if err != nil {
			return err
		}
		return res.err("uploading deletion history")
	}
	mounts = append(mounts, volumeMount{Volume: r.volume, Target: repoMount})
	// Rename in place so interruption leaves the last complete log.
	res, err := b.docker.run(ctx, runSpec{Image: ResticImage, Command: "/bin/sh", Mounts: mounts, Network: r.network,
		Args: []string{"-ec", `cd "$1"
tmp=$(mktemp .history.XXXXXX)
trap 'rm -f "$tmp"' EXIT
cat "/history/$2" > "$tmp"
mv -fT "$tmp" "$2"`, "publish", r.location, DeletionLogFile}})
	if err != nil {
		return err
	}
	return res.err("publishing deletion history")
}

func (b *Backup) bucketHistory(ctx context.Context, r repository, mounts []volumeMount, args ...string) (resticResult, error) {
	s := r.bucket
	args = append(args, ":s3:"+s.Bucket+"/"+s.Prefix+"/"+DeletionLogFile,
		"--config=/dev/null", "--s3-provider=Other", "--s3-env-auth", "--s3-no-check-bucket",
		"--s3-endpoint="+s.Endpoint, "--ignore-times", "--retries=1")
	if s.Region != "" {
		args = append(args, "--s3-region="+s.Region)
	}
	return b.docker.run(ctx, runSpec{Image: rcloneImage, Command: "/usr/local/bin/rclone", Args: args, Env: r.env, Mounts: mounts, Network: r.network})
}

// Missing, unreadable and unauthenticated logs all require review.
func (b *Backup) destinationHistory(ctx context.Context, r repository, key string) history {
	ctx, cancel := context.WithTimeout(ctx, b.cfg.ProbeTimeout)
	defer cancel()
	var res resticResult
	var err error
	if r.bucket != nil {
		res, err = b.bucketHistory(ctx, r, nil, "cat")
	} else {
		res, err = b.docker.run(ctx, runSpec{Image: ResticImage, Command: "/bin/cat", Mounts: []volumeMount{{Volume: r.volume, Target: repoMount, ReadOnly: true}}, Network: r.network, Args: []string{r.location + "/" + DeletionLogFile}})
	}
	if err != nil || res.err("reading deletion history") != nil {
		return history{}
	}
	h, _ := openHistory(res.Stdout, key)
	return h
}
