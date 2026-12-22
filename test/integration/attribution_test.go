package integration_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Build unreferenced objects in an empty temporary repository. This also
// verifies Git's own trailer handling, including other sign-off lines.
func TestAttributionChecksOnlyNewIdentities(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("requires git")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("requires sh")
	}
	script, err := filepath.Abs("../../scripts/check-attribution.sh")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	// Avoid inheriting repository paths or credentials from a calling hook.
	environment := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "GIT_DIR=" + filepath.Join(dir, "history.git"),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.invalid"}
	author := "Test"
	email := "test@example.invalid"
	git := func(t *testing.T, input string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(environment, "GIT_AUTHOR_NAME="+author, "GIT_AUTHOR_EMAIL="+email)
		cmd.Stdin = strings.NewReader(input)
		output, err := cmd.Output()
		if err != nil {
			t.Fatalf("git %s: %v", args[0], err)
		}
		return strings.TrimSpace(string(output))
	}
	git(t, "", "init", "--bare", "--quiet")
	tree := git(t, "", "mktree")
	base := git(t, "Old attribution\n\nCo-authored-by: Cursor <cursoragent@cursor.com>\n", "commit-tree", tree)
	for _, test := range []struct {
		name, author, email, message string
		block                        bool
	}{
		{"historical credit", "Test", "test@example.invalid", "Ordinary update", false},
		{"mentions in prose", "Test", "test@example.invalid", "Document Cursor and cursoragent@cursor.com in prose", false},
		{"human co-author", "Test", "test@example.invalid", "Co-authored-by: Another Developer <member@example.invalid>", false},
		{"similar address", "Test", "cursoragent@example.invalid", "Update cursor position", false},
		{"author name", "CursorAgent", "test@example.invalid", "Update", true},
		{"author address", "Test", "cursoragent@cursor.com", "Update", true},
		{"older noreply", "Test", "cursoragent@users.noreply.github.com", "Update", true},
		{"github noreply", "Test", "199161495+cursoragent@users.noreply.github.com", "Update", true},
		{"mixed case", "Test", "test@example.invalid", "co-AUTHORED-BY: Cursor Agent <test@example.invalid>", true},
		{"co-author email", "Test", "test@example.invalid", "Co-authored-by: Automated <CURSORAGENT@cursor.com>\nSigned-off-by: Test <test@example.invalid>", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			author, email = test.author, test.email
			head := git(t, "Subject\n\n"+test.message+"\n", "commit-tree", tree, "-p", base)
			cmd := exec.Command("sh", script, base, head)
			cmd.Dir = dir
			cmd.Env = environment
			output, err := cmd.CombinedOutput()
			if test.block {
				var exit *exec.ExitError
				if !errors.As(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(string(output), "attribution") {
					t.Fatalf("expected attribution rejection, got %v %s", err, output)
				}
			} else if err != nil {
				t.Fatalf("rejected unrelated work: %v %s", err, output)
			}
		})
	}
}
