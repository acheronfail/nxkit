package gui

import (
	"context"
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"github.com/stretchr/testify/require"
	"os"
	"path/filepath"
	"testing"
)

func TestBrowserNavigation(t *testing.T) {
	useTabTestApp(t)
	var b *fileBrowser
	root := []browserEntry{{name: "file10", size: 1}, {name: "file2", size: 9}, {name: "docs", dir: true}}
	load := func(dir string) {
		if dir == "/" {
			b.show(dir, root)
		} else {
			b.show(dir, []browserEntry{{name: "notes.txt"}})
		}
	}
	b = newFileBrowser(4, load)
	w := test.NewTempWindow(t, b.content)
	w.Resize(fyne.NewSize(530, 400))
	load("/")
	require.Equal(t, "docs", b.visible[0].name)
	require.Equal(t, "file2", b.visible[1].name)
	b.sortBy.SetSelected("Size ↑")
	require.Equal(t, "file10", b.visible[1].name)
	b.search.SetText("DOC")
	b.list.TypedKey(&fyne.KeyEvent{Name: fyne.KeyDown})
	b.list.TypedKey(&fyne.KeyEvent{Name: fyne.KeyReturn})
	require.Equal(t, "/docs", b.dir)
	test.Tap(b.back)
	require.Equal(t, "DOC", b.search.Text)
	require.Equal(t, 0, b.selected)
	test.Tap(b.forward)
	require.Equal(t, "/docs", b.dir)
	b.list.TypedKey(&fyne.KeyEvent{Name: fyne.KeyBackspace})
	require.Equal(t, "/", b.dir)
	require.True(t, b.forward.Disabled())
}

func TestBrowserSelection(t *testing.T) {
	useTabTestApp(t)
	b := newFileBrowser(4, nil)
	test.NewTempWindow(t, b.content)
	b.multi = true
	b.show("/", []browserEntry{{name: "A"}, {name: "B"}, {name: "C"}})
	b.selectIndex(0)
	b.choose(2, fyne.KeyModifierShift)
	require.Len(t, b.selection(), 3)
	b.choose(1, fyne.KeyModifierSuper)
	require.Equal(t, []browserEntry{b.visible[0], b.visible[2]}, b.selection())
	b.list.TypedShortcut(&fyne.ShortcutSelectAll{})
	require.Len(t, b.selection(), 3)
	b.search.SetText("C")
	require.Empty(t, b.selection())
	b.selectAll()
	require.Len(t, b.selection(), 1)
	b.list.TypedKey(&fyne.KeyEvent{Name: fyne.KeyEscape})
	require.Empty(t, b.selection())
}

func TestBrowserExport(t *testing.T) {
	parent := t.TempDir()
	write := func(_ browserEntry, source, out string) error { return os.WriteFile(out, []byte(source), 0600) }
	children := func(string) ([]browserEntry, error) { return []browserEntry{{name: "note"}}, nil }
	root, err := exportBrowserTree(context.Background(), parent, "/src", []browserEntry{{name: "docs", dir: true}, {name: "readme"}}, children, write)
	require.NoError(t, err)
	data, err := os.ReadFile(filepath.Join(root, "docs", "note"))
	require.NoError(t, err)
	require.Equal(t, "/src/docs/note", string(data))
	for _, name := range []string{"", "..", "../escape", "/tmp", "a/b", "C:drive", "duplicate"} {
		_, err = exportBrowserTree(context.Background(), parent, "/", []browserEntry{{name: "duplicate"}, {name: name}}, children, write)
		require.Error(t, err)
	}
}
