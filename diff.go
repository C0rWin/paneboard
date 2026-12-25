package main

import (
	"fmt"
	"strings"
)

const maxDiffLines = 5000

// diffMsg carries a pane's diff to the preview area: the whole session's, or one file's.
type diffMsg struct {
	id    string
	path  string // the file, "" for the whole session
	lines []string
	refs  []lineRef // a file's line per row, nil when no row is one
	err   error
	msg   bool // the agent's plan and reply from c, laid out by layoutMessage
}

// diffBase is what the diff compares against: the commit before the session, else HEAD.
func diffBase(g *GitInfo) string {
	if g != nil && g.SessionBase != "" {
		return g.SessionBase
	}
	return "HEAD"
}

// emptyTree is git's id for the empty tree.
const emptyTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

// usableBase swaps HEAD for the empty tree in a repository with no commit yet, where
// diffing against HEAD fails; everything there is new.
func usableBase(dir, base string) string {
	if base != "HEAD" {
		return base
	}
	if _, err := runCmd(dir, "git", "rev-parse", "--verify", "-q", "HEAD"); err != nil {
		return emptyTree
	}
	return base
}

// diff is the working tree against diffBase, so it holds both the session's commits and
// what is still uncommitted.
func (liveBackend) diff(p Pane) (string, error) {
	if _, err := lookTool("git"); err != nil {
		return "", err
	}
	dir := p.Path
	if p.Git != nil && p.Git.Root != "" {
		dir = p.Git.Root
	}
	base := usableBase(dir, diffBase(p.Git))
	stat, err := runCmd(dir, "git", "diff", "--no-ext-diff", "--stat", "--color=always", base)
	if err != nil {
		return "", err
	}
	patch, err := runCmd(dir, "git", "diff", "--no-ext-diff", "--color=always", base)
	if err != nil {
		return "", err
	}
	status, err := runCmd(dir, "git", "status", "--porcelain")
	if err != nil {
		return "", err
	}
	var untracked []string
	for _, l := range strings.Split(string(status), "\n") {
		if f, ok := strings.CutPrefix(l, "?? "); ok {
			untracked = append(untracked, f)
		}
	}
	return joinDiff(base, string(stat), string(patch), untracked), nil
}

// joinDiff lays out the stat, the untracked files and the full patch.
func joinDiff(base, stat, patch string, untracked []string) string {
	stat, patch = strings.TrimRight(stat, "\n"), strings.TrimRight(patch, "\n")
	if stat == "" && patch == "" && len(untracked) == 0 {
		return "no changes against " + shortRev(base)
	}
	var b strings.Builder
	if stat != "" {
		b.WriteString(stat + "\n")
	}
	if len(untracked) > 0 {
		fmt.Fprintf(&b, "untracked: %s\n", strings.Join(untracked, ", "))
	}
	if patch != "" {
		b.WriteString("\n" + patch)
	}
	return strings.TrimRight(b.String(), "\n")
}

// diffLines splits a diff for the preview box: tabs expanded so borders line up, and
// capped so a huge lockfile change stays cheap to scroll.
func diffLines(text string) []string {
	lines := strings.Split(strings.ReplaceAll(text, "\t", "    "), "\n")
	if n := len(lines); n > maxDiffLines {
		lines = append(lines[:maxDiffLines], fmt.Sprintf("… %d more lines", n-maxDiffLines))
	}
	return lines
}

func shortRev(rev string) string {
	if len(rev) > 7 && strings.Trim(rev, "0123456789abcdef") == "" {
		return rev[:7]
	}
	return rev
}
