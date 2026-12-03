package objectstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path"
	"regexp"
	"strings"
	"time"
)

var destinationPattern = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_-]*:[a-zA-Z0-9_.-]+(/[a-zA-Z0-9_.-]+)*$`)

type Rclone struct{ destination string }

func New(destination string) (Rclone, error) {
	if !destinationPattern.MatchString(destination) || strings.Contains("/"+strings.Replace(destination, ":", "/", 1)+"/", "/../") ||
		strings.Contains("/"+strings.Replace(destination, ":", "/", 1)+"/", "/./") {
		return Rclone{}, fmt.Errorf("BACKUP_DESTINATION must be a named rclone remote, bucket and optional prefix")
	}
	return Rclone{destination}, nil
}

func (r Rclone) command(ctx context.Context, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, "rclone", append(args, "--contimeout=15s", "--timeout=2m", "--retries=2", "--low-level-retries=3")...)
}

func (r Rclone) Size(ctx context.Context, key string) (int64, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	out, err := r.command(ctx, "lsjson", "--stat", r.destination+"/"+key).Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && (exit.ExitCode() == 3 || exit.ExitCode() == 4) {
			return 0, false, nil
		}
		return 0, false, commandError(ctx, "stat", err)
	}
	var item *struct {
		Size  *int64
		IsDir bool
	}
	if err := json.Unmarshal(out, &item); err != nil {
		return 0, false, fmt.Errorf("invalid rclone stat response")
	}
	if item == nil {
		return 0, false, nil
	}
	if item.IsDir {
		// On bucket remotes --stat also returns a directory for a missing key.
		// Check its parent to distinguish that case from a real prefix collision.
		parent, name := path.Split(key)
		out, err := r.command(ctx, "lsjson", "--include", "/"+name, "--include", "/"+name+"/", r.destination+"/"+parent).Output()
		if err != nil {
			return 0, false, commandError(ctx, "list", err)
		}
		var entries []struct {
			Name  string
			IsDir bool
			Size  *int64
		}
		if err := json.Unmarshal(out, &entries); err != nil || entries == nil {
			return 0, false, fmt.Errorf("invalid rclone list response")
		}
		for _, entry := range entries {
			if entry.Name == name {
				if entry.IsDir || entry.Size == nil || *entry.Size < 0 {
					return 0, false, fmt.Errorf("expected a stored file")
				}
				return *entry.Size, true, nil
			}
		}
		return 0, false, nil
	}
	if item.Size == nil || *item.Size < 0 {
		return 0, false, fmt.Errorf("expected a stored file")
	}
	return *item.Size, true, nil
}

func (r Rclone) Put(ctx context.Context, key, file string) error {
	err := r.command(ctx, "copyto", "--checksum", "--immutable", "--s3-no-check-bucket", file, r.destination+"/"+key).Run()
	if err != nil {
		return commandError(ctx, "upload", err)
	}
	return nil
}

func commandError(ctx context.Context, op string, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return fmt.Errorf("rclone %s exited %d", op, exit.ExitCode())
	}
	return fmt.Errorf("could not start rclone for %s (check PATH)", op)
}
