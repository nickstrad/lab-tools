package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestExecutableAndLoader(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "artifact-backup")
	cmd := exec.CommandContext(t.Context(), "go", "build", "-o", bin, ".")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	cmd = exec.CommandContext(t.Context(), bin, "--help")
	if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "artifact-backup sync") {
		t.Fatalf("help: %v\n%s", err, out)
	}
	cmd = exec.CommandContext(t.Context(), bin, "unknown")
	if out, err := cmd.CombinedOutput(); exitCode(err) != 2 {
		t.Fatalf("syntax: %v\n%s", err, out)
	}

	loader, err := filepath.Abs("../../scripts/load-config.sh")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, ".secrets"), 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, content string, mode os.FileMode) string {
		t.Helper()
		file := filepath.Join(root, name)
		if err := os.WriteFile(file, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
		return file
	}
	config := write("backup.env", "BACKUP_REPOSITORIES='owner/repo'\nBACKUP_DESTINATION='labbackup:bucket/prefix'\nRCLONE_CONFIG_LABBACKUP_PROVIDER=Cloudflare\nBACKUP_OTLP_METRICS_URL=''\n", 0600)
	secret := write(".secrets/cloudflare_r2.txt", "RCLONE_CONFIG_LABBACKUP_ACCESS_KEY_ID='dummy-key'\nRCLONE_CONFIG_LABBACKUP_SECRET_ACCESS_KEY=\"dummy-secret\"\n", 0600)
	marker := filepath.Join(root, "stored")
	_ = write("rclone", `#!/bin/sh
set -eu
[ "$RCLONE_CONFIG_LABBACKUP_ACCESS_KEY_ID" = dummy-key ]
[ "$RCLONE_CONFIG_LABBACKUP_SECRET_ACCESS_KEY" = dummy-secret ]
case "$1" in
 lsjson)
   [ "$2" = --stat ]
   case "$3" in labbackup:bucket/prefix/local/*/sample.tar) ;; *) exit 2 ;; esac
   if [ -f "$FAKE_STORE" ]; then printf '{"Size":3,"IsDir":false}\n'; else printf 'null\n'; fi
   ;;
 copyto)
   [ "$2" = --checksum ] && [ "$3" = --immutable ]
   for value do
    if [ -f "$value" ]; then /bin/cp "$value" "$FAKE_STORE"; exit 0; fi
   done
   exit 2
   ;;
 *) exit 2 ;;
esac
`, 0700)
	file := write("sample.tar", "abc", 0600)
	run := func(source string, command []string, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(t.Context(), command[0], append(command[1:], args...)...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "PATH="+root+":"+os.Getenv("PATH"), "FAKE_STORE="+marker,
			"ARTIFACT_BACKUP_CONFIG="+config, "ARTIFACT_BACKUP_R2_SECRETS=.secrets/cloudflare_r2.txt",
			"ARTIFACT_BACKUP_SECRET_SOURCE="+source, "RCLONE_CONFIG_LABBACKUP_ACCESS_KEY_ID=",
			"RCLONE_CONFIG_LABBACKUP_SECRET_ACCESS_KEY=")
		return cmd.CombinedOutput()
	}
	for _, want := range []string{"uploaded", "skipped"} {
		out, err := run("file", []string{"bash", loader}, bin, "backup", file)
		if err != nil || !strings.Contains(string(out), `"status":"`+want+`"`) || strings.Contains(string(out), "dummy-secret") {
			t.Fatalf("%s: %v\n%s", want, err, out)
		}
	}
	data, err := os.ReadFile(marker)
	if string(data) != "abc" || err != nil {
		t.Fatalf("stored %q: %v", data, err)
	}
	if err := os.WriteFile(secret, []byte("do-not-echo-this-invalid-value\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := run("file", []string{"bash", loader}, bin, "backup", file); exitCode(err) != 1 ||
		!strings.Contains(string(out), "invalid R2 credential assignment") || strings.Contains(string(out), "do-not-echo") {
		t.Fatalf("invalid credential format: %v\n%s", err, out)
	}
	if out, err := run("", []string{"bash", loader}, bin, "backup", file); exitCode(err) != 1 ||
		!strings.Contains(string(out), "R2 S3 Access Key ID") || strings.Contains(string(out), "invalid R2 credential assignment") {
		t.Fatalf("missing Infisical keys: %v\n%s", err, out)
	}
	wrapper := write("lab-secrets", `#!/bin/sh
set -eu
[ "$1" = run ] && [ "$2" = -- ]
shift 2
export RCLONE_CONFIG_LABBACKUP_ACCESS_KEY_ID=dummy-key
export RCLONE_CONFIG_LABBACKUP_SECRET_ACCESS_KEY=dummy-secret
exec "$@"
`, 0700)
	out, err := run("", []string{wrapper, "run", "--", "bash", loader}, bin, "backup", file)
	if err != nil || !strings.Contains(string(out), `"status":"skipped"`) || strings.Contains(string(out), "dummy-secret") {
		t.Fatalf("Infisical injection: %v\n%s", err, out)
	}
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	if exit, ok := err.(*exec.ExitError); ok {
		return exit.ExitCode()
	}
	return -1
}
