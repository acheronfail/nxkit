package gui

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Each batch gets a fresh directory. Never merge a tree from a device or
// archive into pre-existing local folders or follow a destination symlink.
func exportBrowserTree(ctx context.Context, parent, source string, entries []browserEntry, children func(string) ([]browserEntry, error), write func(browserEntry, string, string) error) (string, error) {
	root, err := os.MkdirTemp(parent, "NXKit export-")
	if err != nil {
		return "", err
	}
	var walk func(string, string, []browserEntry, int) error
	walk = func(src, dst string, rows []browserEntry, depth int) error {
		if depth > 128 {
			return fmt.Errorf("folder nesting exceeds 128 levels")
		}
		for _, e := range rows {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !safeExportName(e.name) {
				return fmt.Errorf("cannot save %q as a local filename", e.name)
			}
			next, out := path.Join(src, e.name), filepath.Join(dst, e.name)
			if e.dir {
				if err := os.Mkdir(out, 0755); err != nil {
					return err
				}
				nested, err := children(next)
				if err != nil {
					return err
				}
				if err = walk(next, out, nested, depth+1); err != nil {
					return err
				}
			} else {
				if _, err := os.Lstat(out); !os.IsNotExist(err) {
					return fmt.Errorf("cannot create %s without replacing another file", out)
				}
				if err := write(e, next, out); err != nil {
					return fmt.Errorf("%s: %w", next, err)
				}
			}
		}
		return nil
	}
	if err := walk(source, root, entries, 0); err != nil {
		return root, fmt.Errorf("copy stopped in %s: %w", root, err)
	}
	return root, nil
}
func safeExportName(name string) bool {
	return filepath.IsLocal(name) && name != "." && !strings.ContainsAny(name, "/\\:\x00")
}
