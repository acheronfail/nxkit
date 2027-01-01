package gui

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"github.com/stretchr/testify/require"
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
