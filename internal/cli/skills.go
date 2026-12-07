package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/tesserahq/tessera-cli/internal/output"
	"github.com/tesserahq/tessera-cli/skills"
)

const skillName = "tessera"

var (
	skillNameLine    = regexp.MustCompile(`(?m)^name:\s*"?tessera"?\s*$`)
	skillVersionLine = regexp.MustCompile(`(?m)^\s*version:\s*"?([^"\s]+)"?\s*$`)
)

// skillTree maps slash-separated relative paths to file contents.
type skillTree map[string][]byte

func bundledSkill() (skillTree, error) {
	tree := skillTree{}
	err := fs.WalkDir(skills.FS, skillName, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := skills.FS.ReadFile(p)
		tree[strings.TrimPrefix(p, skillName+"/")] = raw
		return err
	})
	return tree, err
}

func (t skillTree) version() string {
	if m := skillVersionLine.FindSubmatch(t["SKILL.md"]); m != nil {
		return string(m[1])
	}
	return ""
}

func (t skillTree) digest() string {
	names := make([]string, 0, len(t))
	for n := range t {
		names = append(names, n)
	}
	sort.Strings(names)
	h := sha256.New()
	for _, n := range names {
		sum := sha256.Sum256(t[n])
		h.Write([]byte(n + "\x00" + hex.EncodeToString(sum[:]) + "\n"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// installedSkill describes what currently occupies a skill destination.
type installedSkill struct {
	Kind    string // missing, skill, symlink, foreign
	Version string
	Digest  string
}

func readInstalled(dest string) (installedSkill, error) {
	info, err := os.Lstat(dest)
	if errors.Is(err, fs.ErrNotExist) {
		return installedSkill{Kind: "missing"}, nil
	}
	if err != nil {
		return installedSkill{}, err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return installedSkill{Kind: "symlink"}, nil
	}
	if !info.IsDir() {
		return installedSkill{Kind: "foreign"}, nil
	}
	tree := skillTree{}
	err = filepath.WalkDir(dest, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			if d.IsDir() {
				return nil
			}
			return errors.New("unexpected non-regular file")
		}
		rel, _ := filepath.Rel(dest, p)
		raw, err := os.ReadFile(p)
		tree[filepath.ToSlash(rel)] = raw
		return err
	})
	if err != nil || !skillNameLine.Match(tree["SKILL.md"]) {
		return installedSkill{Kind: "foreign"}, nil
	}
	return installedSkill{Kind: "skill", Version: tree.version(), Digest: tree.digest()}, nil
}

type skillTarget struct{ Name, Root string }

// skillTargets resolves destinations from explicit flags only; HOME comes from the
// injected environment so nothing falls back to a real user directory unexpectedly.
func (a *app) skillTargets(targets []string, dir string, required bool) ([]skillTarget, error) {
	if len(targets) == 0 && dir == "" {
		if required {
			return nil, output.Fail(1, "validation", "Choose where to install the skill.", "Use --target claude, --target codex, or --dir <skills-directory>.")
		}
		targets = []string{"claude", "codex"}
	}
	var out []skillTarget
	seen := map[string]bool{}
	home := func() (string, error) {
		h := a.o.Getenv("HOME")
		if !filepath.IsAbs(h) {
			return "", output.Fail(1, "validation", "HOME is not an absolute path.", "Set HOME or use --dir <skills-directory>.")
		}
		return h, nil
	}
	for _, t := range targets {
		var root string
		switch t {
		case "claude":
			base := a.o.Getenv("CLAUDE_CONFIG_DIR")
			if base == "" {
				h, err := home()
				if err != nil {
					return nil, err
				}
				base = filepath.Join(h, ".claude")
			}
			root = filepath.Join(base, "skills")
		case "codex":
			base := a.o.Getenv("CODEX_HOME")
			if base == "" {
				h, err := home()
				if err != nil {
					return nil, err
				}
				base = filepath.Join(h, ".codex")
			}
			root = filepath.Join(base, "skills")
		default:
			return nil, output.Fail(1, "validation", "Unsupported --target.", "Choose claude or codex, or use --dir <skills-directory>.")
		}
		if !filepath.IsAbs(root) {
			return nil, output.Fail(1, "validation", "The agent configuration directory must be an absolute path.", "Check CLAUDE_CONFIG_DIR/CODEX_HOME or use --dir.")
		}
		if !seen[root] {
			seen[root] = true
			out = append(out, skillTarget{t, root})
		}
	}
	if dir != "" {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return nil, output.Fail(1, "validation", "Invalid --dir.", "")
		}
		if !seen[abs] {
			out = append(out, skillTarget{"dir", abs})
		}
	}
	return out, nil
}

// withResolved reports where a symlinked skills directory really points.
func withResolved(r map[string]any, root string) map[string]any {
	if real, err := filepath.EvalSymlinks(root); err == nil && real != root {
		r["resolved_path"] = filepath.Join(real, skillName)
	}
	return r
}

func describe(t skillTarget, dest string, cur installedSkill, bundled skillTree) map[string]any {
	r := withResolved(map[string]any{"target": t.Name, "path": dest, "state": cur.Kind}, t.Root)
	if cur.Kind == "skill" {
		r["version"] = cur.Version
		r["up_to_date"] = cur.Digest == bundled.digest()
	} else {
		r["up_to_date"] = false
	}
	return r
}

func writeSkill(dir string, tree skillTree) error {
	for rel, raw := range tree {
		p := filepath.Join(dir, filepath.FromSlash(path.Clean(rel)))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, raw, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// installSkill stages the bundled skill next to the destination and swaps it in.
// A previous Tessera skill is replaced; anything else is moved aside, never deleted.
func installSkill(dest string, cur installedSkill, tree skillTree, now time.Time) (backup string, err error) {
	root := filepath.Dir(dest)
	if err = os.MkdirAll(root, 0o755); err != nil {
		return "", err
	}
	stage, err := os.MkdirTemp(root, ".tessera-skill-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	if err = writeSkill(stage, tree); err != nil {
		return "", err
	}
	var old string
	switch cur.Kind {
	case "skill":
		old = stage + ".previous"
	case "symlink", "foreign":
		backup = dest + ".backup-" + now.UTC().Format("20060102T150405Z")
		old = backup
	}
	if old != "" {
		if err = os.Rename(dest, old); err != nil {
			return "", err
		}
	}
	if err = os.Rename(stage, dest); err != nil {
		if old != "" {
			_ = os.Rename(old, dest)
		}
		return "", err
	}
	if cur.Kind == "skill" {
		_ = os.RemoveAll(old)
	}
	return backup, nil
}

func (a *app) skillsCommands() *cobra.Command {
	root := group("skills", "Install or inspect the agent skill bundled with this CLI")
	root.Long = "The Tessera agent skill is embedded in the binary, so its guidance always matches the installed commands. Install it into Claude Code (~/.claude/skills or $CLAUDE_CONFIG_DIR/skills), Codex (~/.codex/skills or $CODEX_HOME/skills), or any skills directory with --dir. Re-run install after upgrading the CLI to refresh it."
	var targets []string
	var dir string
	status := command("status", "Compare installed skills with the bundled skill", "local", "read-only", "tessera skills status --agent\ntessera skills status --dir .claude/skills --agent", cobra.NoArgs, func(*cobra.Command, []string) error {
		bundled, err := bundledSkill()
		if err != nil {
			return output.Fail(7, "api", "The bundled skill cannot be read.", "")
		}
		list, err := a.skillTargets(targets, dir, false)
		if err != nil {
			return err
		}
		rows := []map[string]any{}
		for _, t := range list {
			dest := filepath.Join(t.Root, skillName)
			cur, err := readInstalled(dest)
			if err != nil {
				return output.Fail(1, "validation", "Cannot inspect "+dest+".", "")
			}
			rows = append(rows, describe(t, dest, cur, bundled))
		}
		return a.success(map[string]any{"bundled_version": bundled.version(), "cli_version": a.o.Version, "targets": rows}, "cli", "", "local", nil)
	})
	status.Flags().StringSliceVar(&targets, "target", nil, "claude or codex (repeatable; default: both)")
	status.Flags().StringVar(&dir, "dir", "", "Also inspect <dir>/tessera")
	status.Long = "Read-only. state is missing, skill (a Tessera skill; see version and up_to_date), symlink, or foreign (something else named tessera). Nothing is written."
	var installTargets []string
	var installDir string
	var force bool
	install := command("install", "Install or refresh the bundled skill", "local", "writes agent skill files under the chosen skills directories", "tessera skills install --target claude --agent\ntessera skills install --target claude --target codex --agent\ntessera skills install --dir .claude/skills --agent", cobra.NoArgs, func(*cobra.Command, []string) error {
		bundled, err := bundledSkill()
		if err != nil {
			return output.Fail(7, "api", "The bundled skill cannot be read.", "")
		}
		list, err := a.skillTargets(installTargets, installDir, true)
		if err != nil {
			return err
		}
		type plan struct {
			t    skillTarget
			dest string
			cur  installedSkill
		}
		plans := []plan{}
		for _, t := range list {
			dest := filepath.Join(t.Root, skillName)
			cur, err := readInstalled(dest)
			if err != nil {
				return output.Fail(1, "validation", "Cannot inspect "+dest+".", "")
			}
			if (cur.Kind == "symlink" || cur.Kind == "foreign") && !force {
				return output.Fail(1, "validation", dest+" exists and is not a Tessera skill directory (state: "+cur.Kind+"). Nothing was written.", "Inspect it, or re-run with --force to move it aside to a timestamped backup.")
			}
			plans = append(plans, plan{t, dest, cur})
		}
		now := time.Now()
		if a.o.Now != nil {
			now = a.o.Now()
		}
		rows := []map[string]any{}
		for i, p := range plans {
			row := withResolved(map[string]any{"target": p.t.Name, "path": p.dest, "version": bundled.version()}, p.t.Root)
			if p.cur.Kind == "skill" && p.cur.Digest == bundled.digest() {
				row["action"] = "unchanged"
				rows = append(rows, row)
				continue
			}
			backup, err := installSkill(p.dest, p.cur, bundled, now)
			if err != nil {
				e := output.Fail(1, "validation", "Cannot write "+p.dest+".", "Check permissions; earlier targets in this run were already written.")
				e.Meta = map[string]any{"completed": rows, "failed_target": p.t.Name, "remaining": len(plans) - i - 1}
				return e
			}
			row["action"] = map[string]string{"missing": "installed", "skill": "updated", "symlink": "replaced", "foreign": "replaced"}[p.cur.Kind]
			if p.cur.Kind == "skill" {
				row["previous_version"] = p.cur.Version
			}
			if backup != "" {
				row["backup"] = backup
			}
			rows = append(rows, row)
		}
		return a.success(map[string]any{"bundled_version": bundled.version(), "cli_version": a.o.Version, "targets": rows}, "cli", "", "local", nil)
	})
	install.Flags().StringSliceVar(&installTargets, "target", nil, "claude or codex (repeatable)")
	install.Flags().StringVar(&installDir, "dir", "", "Install into <dir>/tessera, for example a project's .claude/skills")
	install.Flags().BoolVar(&force, "force", false, "Move a non-Tessera file, directory, or symlink named tessera aside to a timestamped backup")
	install.Long = "Writes the skill embedded in this binary to <skills-dir>/tessera for each chosen target. An identical installed skill is left untouched (unchanged); an older or modified Tessera skill is replaced atomically (updated), discarding local edits to it. A symlink or unrelated directory named tessera is refused unless --force, which renames it to tessera.backup-<UTC timestamp> instead of deleting it. All targets are checked before anything is written. Agents may need a restart to pick up the refreshed skill. Bundled skill version is reported as bundled_version; tessera skills status is the read-only check."
	root.AddCommand(status, install)
	return root
}
