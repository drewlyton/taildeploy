package naming

import (
	"bufio"
	"os"
	"sort"
	"strings"
	"testing"
)

// TestCorpusScan reduces a real list of branch names through NodeName and
// reports how many need truncation and which ones collide.
//
// It is skipped unless NAMING_CORPUS names a file with one ref per line, so
// no repository's branch names are committed here. Point it at
// `git for-each-ref --format='%(refname:short)' refs/remotes/origin/` output
// to check a real repository before trusting the naming scheme with it:
//
//	NAMING_CORPUS=/tmp/branches.txt go test ./internal/naming -run Corpus -v
func TestCorpusScan(t *testing.T) {
	path := os.Getenv("NAMING_CORPUS")
	if path == "" {
		t.Skip("set NAMING_CORPUS to a file of ref names to scan")
	}
	project := os.Getenv("NAMING_CORPUS_REPO")
	if project == "" {
		project = "corp"
	}

	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	var refs []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		if line := strings.TrimSpace(sc.Text()); line != "" && line != "HEAD" {
			refs = append(refs, line)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}

	byName := map[string][]string{}
	truncated := 0
	longest := 0
	for _, ref := range refs {
		name := NodeName(project, ref)
		byName[name] = append(byName[name], ref)
		if len(name) > longest {
			longest = len(name)
		}
		if base := Slug(project) + "-" + Slug(ref); len(base) > MaxLabelLen {
			truncated++
		}
		if len(name) > MaxLabelLen {
			t.Errorf("name %q exceeds the label limit", name)
		}
	}

	var collisions [][]string
	for name, group := range byName {
		if len(group) > 1 {
			sort.Strings(group)
			collisions = append(collisions, append([]string{name}, group...))
		}
	}
	sort.Slice(collisions, func(i, j int) bool { return collisions[i][0] < collisions[j][0] })

	t.Logf("project=%s refs=%d distinct_names=%d truncated=%d longest_name=%d",
		project, len(refs), len(byName), truncated, longest)
	t.Logf("collisions=%d", len(collisions))
	for i, c := range collisions {
		if i == 10 {
			t.Logf("... and %d more", len(collisions)-i)
			break
		}
		t.Logf("  %s <- %v", c[0], c[1:])
	}
}
