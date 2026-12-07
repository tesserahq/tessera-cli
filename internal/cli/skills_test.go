package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func skillsHarness(t *testing.T) (*harness, string) {
	t.Helper()
	h := setup(t, "http://127.0.0.1:1")
	home := t.TempDir()
	h.env["HOME"] = home
	return h, home
}

func targetsOf(t *testing.T, v map[string]any) []map[string]any {
	t.Helper()
	out := []map[string]any{}
	for _, x := range v["data"].(map[string]any)["targets"].([]any) {
		out = append(out, x.(map[string]any))
	}
	return out
}

func bundledFiles(t *testing.T) map[string]string {
	t.Helper()
	files := map[string]string{}
	root := filepath.Join("..", "..", "skills", "tessera")
	filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			raw, _ := os.ReadFile(p)
			rel, _ := filepath.Rel(root, p)
			files[filepath.ToSlash(rel)] = string(raw)
		}
		return err
	})
	if len(files) == 0 || !strings.Contains(files["references/modela.md"], "Modela") {
		t.Fatal("bundled skill fixture missing", files)
	}
	return files
}

func TestSkillsInstallStatusAndRefresh(t *testing.T) {
	h, home := skillsHarness(t)
	want := bundledFiles(t)
	v := requireCode(t, h, 0, "skills", "status", "--agent")
	rows := targetsOf(t, v)
	if len(rows) != 2 || rows[0]["state"] != "missing" || rows[1]["path"] != filepath.Join(home, ".codex", "skills", "tessera") {
		t.Fatal(rows)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude")); !os.IsNotExist(err) {
		t.Fatal("status wrote files")
	}
	requireCode(t, h, 1, "skills", "install", "--agent")
	requireCode(t, h, 1, "skills", "install", "--target", "cursor", "--agent")

	v = requireCode(t, h, 0, "skills", "install", "--target", "claude", "--target", "codex", "--agent")
	for _, r := range targetsOf(t, v) {
		if r["action"] != "installed" {
			t.Fatal(r)
		}
	}
	for _, agent := range []string{".claude", ".codex"} {
		dest := filepath.Join(home, agent, "skills", "tessera")
		for rel, content := range want {
			got, err := os.ReadFile(filepath.Join(dest, filepath.FromSlash(rel)))
			if err != nil || string(got) != content {
				t.Fatal("installed file differs", agent, rel)
			}
		}
	}
	v = requireCode(t, h, 0, "skills", "install", "--target", "claude", "--agent")
	if targetsOf(t, v)[0]["action"] != "unchanged" {
		t.Fatal(v)
	}

	// An older or edited Tessera skill is refreshed atomically; stale files go away.
	dest := filepath.Join(home, ".claude", "skills", "tessera")
	os.WriteFile(filepath.Join(dest, "SKILL.md"), []byte("---\nname: tessera\nmetadata:\n  version: \"0.1.0\"\n---\nold\n"), 0o644)
	os.WriteFile(filepath.Join(dest, "references", "retired.md"), []byte("stale"), 0o644)
	v = requireCode(t, h, 0, "skills", "status", "--target", "claude", "--agent")
	if r := targetsOf(t, v)[0]; r["version"] != "0.1.0" || r["up_to_date"] != false {
		t.Fatal(r)
	}
	v = requireCode(t, h, 0, "skills", "install", "--target", "claude", "--agent")
	if r := targetsOf(t, v)[0]; r["action"] != "updated" || r["previous_version"] != "0.1.0" {
		t.Fatal(r)
	}
	if _, err := os.Stat(filepath.Join(dest, "references", "retired.md")); !os.IsNotExist(err) {
		t.Fatal("stale file survived refresh")
	}
	entries, _ := os.ReadDir(filepath.Join(home, ".claude", "skills"))
	if len(entries) != 1 {
		t.Fatal("staging directories left behind", entries)
	}
}

func TestSkillsInstallRefusesForeignDestinations(t *testing.T) {
	h, home := skillsHarness(t)
	skillsRoot := filepath.Join(home, ".claude", "skills")
	foreign := filepath.Join(skillsRoot, "tessera")
	os.MkdirAll(foreign, 0o755)
	os.WriteFile(filepath.Join(foreign, "SKILL.md"), []byte("---\nname: someone-else\n---\n"), 0o644)
	codexLink := filepath.Join(home, ".codex", "skills", "tessera")
	os.MkdirAll(filepath.Dir(codexLink), 0o755)
	os.Symlink(foreign, codexLink)

	v := requireCode(t, h, 0, "skills", "status", "--agent")
	if rows := targetsOf(t, v); rows[0]["state"] != "foreign" || rows[1]["state"] != "symlink" {
		t.Fatal(rows)
	}
	for _, target := range []string{"claude", "codex"} {
		requireCode(t, h, 1, "skills", "install", "--target", target, "--agent")
	}
	if raw, _ := os.ReadFile(filepath.Join(foreign, "SKILL.md")); !strings.Contains(string(raw), "someone-else") {
		t.Fatal("foreign skill modified without --force")
	}
	// A refused target blocks the whole run before anything is written.
	requireCode(t, h, 1, "skills", "install", "--dir", filepath.Join(home, "project", ".claude", "skills"), "--target", "claude", "--agent")
	if _, err := os.Stat(filepath.Join(home, "project")); !os.IsNotExist(err) {
		t.Fatal("partial install before refusal")
	}

	h.opts.Now = nil
	v = requireCode(t, h, 0, "skills", "install", "--target", "claude", "--target", "codex", "--force", "--agent")
	for _, r := range targetsOf(t, v) {
		backup, _ := r["backup"].(string)
		if r["action"] != "replaced" || !strings.Contains(backup, "tessera.backup-") {
			t.Fatal(r)
		}
		if _, err := os.Lstat(backup); err != nil {
			t.Fatal("backup missing", backup)
		}
	}
	matches, _ := filepath.Glob(filepath.Join(skillsRoot, "tessera.backup-*", "SKILL.md"))
	if len(matches) != 1 {
		t.Fatal("foreign directory was not preserved", matches)
	}
}

func TestSkillsHonorAgentHomesAndSymlinkedRoots(t *testing.T) {
	h, home := skillsHarness(t)
	real := filepath.Join(home, "shared-skills")
	os.MkdirAll(real, 0o755)
	claudeHome := filepath.Join(home, "custom-claude")
	os.MkdirAll(claudeHome, 0o755)
	os.Symlink(real, filepath.Join(claudeHome, "skills"))
	h.env["CLAUDE_CONFIG_DIR"] = claudeHome
	h.env["CODEX_HOME"] = filepath.Join(home, "custom-codex")
	v := requireCode(t, h, 0, "skills", "install", "--target", "claude", "--target", "codex", "--agent")
	rows := targetsOf(t, v)
	if rows[0]["path"] != filepath.Join(claudeHome, "skills", "tessera") || rows[1]["path"] != filepath.Join(home, "custom-codex", "skills", "tessera") {
		t.Fatal(rows)
	}
	realPath, _ := filepath.EvalSymlinks(real)
	if rows[0]["resolved_path"] != filepath.Join(realPath, "tessera") {
		t.Fatal("symlinked skills root not reported", rows[0])
	}
	if _, err := os.Stat(filepath.Join(real, "tessera", "references", "modela.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude")); !os.IsNotExist(err) {
		t.Fatal("ignored CLAUDE_CONFIG_DIR")
	}
	delete(h.env, "HOME")
	delete(h.env, "CODEX_HOME")
	requireCode(t, h, 1, "skills", "install", "--target", "codex", "--agent")
	requireCode(t, h, 0, "skills", "install", "--dir", filepath.Join(home, "proj", ".claude", "skills"), "--agent")
	requireCode(t, h, 0, "skills", "--help", "--agent")
}
