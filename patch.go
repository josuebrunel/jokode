package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/josuebrunel/jokod/internal/diff"
)

type patchEdit struct {
	Path string `json:"path"`
	Old  string `json:"old"`
	New  string `json:"new"`
}

type patchFile struct {
	path       string
	oldContent string
	newContent string
}

type patchPlan struct {
	edits []patchEdit
	files []patchFile
}

// prepareApplyPatch validates every edit against the current in-memory file
// contents. Nothing is written until the whole plan succeeds.
func prepareApplyPatch(root *os.Root, edits []patchEdit) (*patchPlan, error) {
	if len(edits) == 0 {
		return nil, fmt.Errorf("edits cannot be empty")
	}
	plan := &patchPlan{edits: edits}
	originals := map[string]string{}
	current := map[string]string{}
	index := map[string]int{}
	for i, edit := range edits {
		rel, err := cleanRelativePath(edit.Path)
		if err != nil {
			return nil, fmt.Errorf("edit %d: %w", i+1, err)
		}
		if rel == "." {
			return nil, fmt.Errorf("edit %d: path is required", i+1)
		}
		if edit.Old == "" {
			return nil, fmt.Errorf("edit %d (%s): old cannot be empty", i+1, rel)
		}
		content, ok := current[rel]
		if !ok {
			b, err := root.ReadFile(rel)
			if err != nil {
				return nil, fmt.Errorf("edit %d (%s): %w", i+1, rel, err)
			}
			content = string(b)
			originals[rel] = content
			current[rel] = content
			index[rel] = len(plan.files)
			plan.files = append(plan.files, patchFile{path: rel, oldContent: content})
		}
		matches := findAllMatches(content, edit.Old)
		if len(matches) == 0 {
			return nil, fmt.Errorf("edit %d (%s): old text not found in file", i+1, rel)
		}
		if len(matches) > 1 {
			var lines []string
			for _, m := range matches {
				lines = append(lines, fmt.Sprintf("  line %d", m.line))
			}
			return nil, fmt.Errorf("edit %d (%s): old text matches %d times (not unique); use more context:\n%s",
				i+1, rel, len(matches), strings.Join(lines, "\n"))
		}
		current[rel] = strings.Replace(content, edit.Old, edit.New, 1)
	}
	for i := range plan.files {
		f := &plan.files[i]
		f.newContent = current[f.path]
	}
	return plan, nil
}

// applyPatchPlan writes every changed file and rolls back already-written files
// if a write fails partway through.
func applyPatchPlan(root *os.Root, plan *patchPlan) error {
	var written []patchFile
	for _, f := range plan.files {
		if f.newContent == f.oldContent {
			continue
		}
		if err := root.WriteFile(f.path, []byte(f.newContent), 0o644); err != nil {
			var rollbackErrs []string
			for i := len(written) - 1; i >= 0; i-- {
				if rerr := root.WriteFile(written[i].path, []byte(written[i].oldContent), 0o644); rerr != nil {
					rollbackErrs = append(rollbackErrs, fmt.Sprintf("%s: %v", written[i].path, rerr))
				}
			}
			if len(rollbackErrs) > 0 {
				return fmt.Errorf("write %s: %w; rollback failed: %s", f.path, err, strings.Join(rollbackErrs, "; "))
			}
			return fmt.Errorf("write %s: %w (no files changed; rolled back %d file(s))", f.path, err, len(written))
		}
		written = append(written, f)
	}
	return nil
}

func runApplyPatch(root *os.Root, a toolArgs, planMode bool) (string, error) {
	if planMode {
		return "", fmt.Errorf("apply_patch not allowed in plan mode")
	}
	plan, err := prepareApplyPatch(root, a.Edits)
	if err != nil {
		return "", err
	}
	if err := applyPatchPlan(root, plan); err != nil {
		return "", err
	}
	paths := make([]string, len(plan.files))
	for i, f := range plan.files {
		paths[i] = f.path
	}
	return fmt.Sprintf("applied %d edits across %d files: %s", len(a.Edits), len(plan.files), strings.Join(paths, ", ")), nil
}

func applyPatchTarget(args toolArgs) string {
	seen := map[string]bool{}
	var paths []string
	for _, edit := range args.Edits {
		rel, err := cleanRelativePath(edit.Path)
		if err != nil || rel == "." {
			continue
		}
		if !seen[rel] {
			seen[rel] = true
			paths = append(paths, rel)
		}
	}
	return strings.Join(paths, ", ")
}

func formatApplyPatchPreview(plan *patchPlan) string {
	var b strings.Builder
	fmt.Fprintf(&b, "apply_patch: %d edit(s) across %d file(s)", len(plan.edits), len(plan.files))
	for _, f := range plan.files {
		if f.newContent == f.oldContent {
			continue
		}
		fmt.Fprintf(&b, "\n\n--- %s\n+++ %s\n", f.path, f.path)
		generated := diff.GenerateDiff(f.oldContent, f.newContent, f.path)
		for _, hunk := range generated.Hunks {
			fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", hunk.OldStart, hunk.OldLines, hunk.NewStart, hunk.NewLines)
			for _, line := range hunk.Lines {
				switch line.Type {
				case "add":
					b.WriteString("+" + line.Content + "\n")
				case "del":
					b.WriteString("-" + line.Content + "\n")
				case "ctx":
					b.WriteString(" " + line.Content + "\n")
				}
			}
		}
	}
	return b.String()
}
