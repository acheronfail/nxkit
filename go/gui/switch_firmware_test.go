package gui

import (
	"encoding/binary"
	"path/filepath"
	"testing"

	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"github.com/acheronfail/nxkit/lib/pfs0"
	"github.com/acheronfail/nxkit/lib/switchlink"
	"github.com/stretchr/testify/require"
)

func TestInstallWarnsAboutHighestFirmwareAndAllowsConfirmation(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newNXKitTheme())
	path := filepath.Join(t.TempDir(), "updates.nsp")
	meta := func(version uint32) []byte {
		d := make([]byte, 0x38)
		d[12], d[14] = 0x81, 0x18
		binary.LittleEndian.PutUint32(d[0x28:], version)
		return d
	}
	_, err := pfs0.Build(path, []pfs0.BuildEntry{{Name: "new.cnmt", Data: meta(0x5c600000)}, {Name: "old.cnmt", Data: meta(0x58000000)}})
	require.NoError(t, err)
	deps := defaultToolsTabDependencies()
	updates := make(chan func(), 2)
	deps.updateUI = func(f func()) { updates <- f }
	tools, _, pane, _ := newSwitchTools(deps)
	window := test.NewTempWindow(t, pane.region)
	previous := mainWindow
	mainWindow = window
	t.Cleanup(func() { mainWindow = previous })
	pane.drop(path)
	render := func(version string) {
		s := switchlink.Snapshot{Connected: true, Device: switchlink.Device{Firmware: version}}
		tools.snapshot = s
		for _, r := range tools.render {
			r(s)
		}
	}
	render("23.5.0")
	install := findVisibleButtonByText(t, pane.region, "Install")
	require.True(t, install.Disabled())
	applyUIUpdate(t, updates)
	tools.session = &switchlink.Session{}
	render("23.5.0")
	require.False(t, install.Disabled())
	requireTabLabelContaining(t, pane.region, "Requires Horizon 23.6.0 or later. This Switch runs 23.5.0")
	test.Tap(install)
	popup := window.Canvas().Overlays().Top().(*widget.PopUp)
	require.NotNil(t, findButtonByText(t, popup.Content, "Install anyway"))
	test.Tap(findButtonByText(t, popup.Content, "Cancel"))
	require.Nil(t, window.Canvas().Overlays().Top())
	require.Zero(t, tools.session.Snapshot().Job.ID)
	render("23.6.0")
	require.False(t, install.Disabled())
	render("24.0.0")
	require.False(t, install.Disabled())
}

func TestFirmwareApprovalRequiresInstallAnyway(t *testing.T) {
	test.NewTempApp(t)
	window := test.NewTempWindow(t, widget.NewLabel("Install"))
	previous := mainWindow
	mainWindow = window
	t.Cleanup(func() { mainWindow = previous })
	var decisions []bool
	for _, choice := range []string{"Cancel", "Install anyway"} {
		confirmFirmware("game.nsp", "23.6.0", "23.5.0", func(ok bool) { decisions = append(decisions, ok) })
		popup := window.Canvas().Overlays().Top().(*widget.PopUp)
		test.Tap(findButtonByText(t, popup.Content, choice))
	}
	require.Equal(t, []bool{false, true}, decisions)
}
