package gui

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"github.com/stretchr/testify/require"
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
	test.Tap(b.headings[bySize])
	test.Tap(b.headings[bySize])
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

func TestBrowserColumnsPreserveSelection(t *testing.T) {
	useTabTestApp(t)
	b := newFileBrowser(5, nil)
	test.NewTempWindow(t, b.content)
	b.multi = true
	b.setColumns(byName, byType, byModified, bySize)
	b.show("/", []browserEntry{
		{name: "docs", dir: true},
		{name: "a.txt", size: 2, modified: 25},
		{name: "b.ini", size: 7},
		{name: "c.bin", size: 4, modified: 70},
	})
	b.selectIndex(1)
	b.choose(3, fyne.KeyModifierControl)
	for _, step := range []struct {
		col          browserColumn
		title, first string
	}{
		{bySize, "Size ↓", "b.ini"},
		{bySize, "Size ↑", "a.txt"},
		{byType, "Type ↑", "c.bin"},
		{byType, "Type ↓", "a.txt"},
		{byModified, "Modified ↓", "c.bin"},
		{byModified, "Modified ↑", "a.txt"},
		{byName, "Name ↑", "a.txt"},
		{byName, "Name ↓", "c.bin"},
	} {
		test.Tap(b.headings[step.col])
		require.Equal(t, step.title, b.headings[step.col].Text)
		require.Equal(t, "docs", b.visible[0].name)
		require.Equal(t, step.first, b.visible[1].name)
		require.ElementsMatch(t, []browserEntry{b.entries[1], b.entries[3]}, b.selection())
		require.Equal(t, 3, b.visible[b.selected].index)
		require.Equal(t, 3, b.visible[b.anchor].index)
		require.Equal(t, "2 selected", b.status.Text)
	}
	b.setBusy(true)
	require.True(t, b.headings[byName].Disabled())
	b.setBusy(false)
	b.setColumns(byName)
	require.Len(t, b.headings, 1)
	row := newBrowserRow(b)
	row.bind(0)
	require.False(t, row.dateCell.Visible())
	require.False(t, row.typeCell.Visible())
	require.True(t, row.open.Visible())
}
