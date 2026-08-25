// Package migrations embeds the ordered SQL migration files so the binary can
// create or upgrade a database without shipping loose files.
package migrations

import (
	"embed"
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"
)

//go:embed *.sql
var files embed.FS

// Migration is one versioned schema step.
type Migration struct {
	Version int
	Name    string
	SQL     string
}

// All returns every embedded migration ordered by version. Duplicate or
// unparsable version prefixes are reported as errors instead of being skipped,
// because a silently ignored migration would corrupt a production upgrade.
func All() ([]Migration, error) {
	entries, err := fs.ReadDir(files, ".")
	if err != nil {
		return nil, err
	}
	seen := make(map[int]string, len(entries))
	out := make([]Migration, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		parts := strings.SplitN(entry.Name(), "_", 2)
		if len(parts) != 2 {
			return nil, fmt.Errorf("migration %q must use the <version>_<name>.sql layout", entry.Name())
		}
		version, err := strconv.Atoi(parts[0])
		if err != nil {
			return nil, fmt.Errorf("migration %q has a non numeric version: %w", entry.Name(), err)
		}
		if previous, duplicate := seen[version]; duplicate {
			return nil, fmt.Errorf("migration version %d is used by both %q and %q", version, previous, entry.Name())
		}
		body, err := files.ReadFile(entry.Name())
		if err != nil {
			return nil, err
		}
		seen[version] = entry.Name()
		out = append(out, Migration{
			Version: version,
			Name:    strings.TrimSuffix(parts[1], ".sql"),
			SQL:     string(body),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })
	return out, nil
}
