package gui

import (
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/acheronfail/nxkit/lib/switchlink"
	"github.com/stretchr/testify/require"
)

func TestSwitchJobProgressKeepsItsLayoutWhileRunning(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newNXKitTheme())
	const mib = 1024 * 1024
	for _, width := range []float32{960, 360} {
		tools := &switchTools{}
		panel := tools.jobFeedback(&fileToolPane{}, false)
		window := test.NewTempWindow(t, panel)
		window.Resize(fyne.NewSize(width, 540))
		job := switchlink.Job{ID: 1, Action: "install", Name: "example.nsz", Target: "sd", State: "queued", SourceSize: 8 * mib}
		render := func(connected bool) {
			tools.render[0](switchlink.Snapshot{Job: job, Connected: connected})
			panel.Refresh()
		}
		render(true)
		cancel := findVisibleButtonByText(t, panel, "Cancel")
		var tracks []*fyne.Container
		var placeValues []*widget.Label
		visitTabWidgets(panel, func(object fyne.CanvasObject) {
			if group, ok := object.(*fyne.Container); ok {
				if _, ok := group.Layout.(toolProgressLayout); ok {
					tracks = append(tracks, group)
				}
			}
			if label, ok := object.(*widget.Label); ok && label.Text == missingProgress {
				placeValues = append(placeValues, label)
			}
		})
		require.Len(t, tracks, 2)
		driver := fyne.CurrentApp().Driver()
		position := driver.AbsolutePositionForObject
		layout := func() []fyne.Position {
			positions := []fyne.Position{position(cancel), position(tracks[0]), position(tracks[1])}
			for _, label := range placeValues {
				positions = append(positions, position(label))
			}
			return positions
		}
		initial := layout()
		progressHeight := panel.MinSize().Height
		job.State, job.Phase, job.Written, job.Total = "running", "write-nca", 4*mib, 8*mib
		job.Progress = switchlink.JobProgress{Reported: true, Item: "1234567890abcdef1234567890abcdef.nca",
			Elapsed: 125, Rate: 2 * mib, ReceiveRate: mib, Received: 2 * mib,
			ContentDone: 12 * mib, ContentTotal: 16 * mib, FilesDone: 1, FilesTotal: 3, Capacity: 64 * mib}
		render(true)
		requireTabLabel(t, panel, "Writing content")
		requireTabLabel(t, panel, "00:02:05")
		requireTabLabel(t, panel, "00:00:02")
		requireTabLabel(t, panel, "0 B")
		require.Equal(t, initial, layout())
		require.False(t, cancel.Disabled())
		job.Phase, job.Progress.Rate = "verify-nca", 0
		render(true)
		requireTabLabel(t, panel, "Checking installed content")
		require.Equal(t, initial, layout())
		render(false)
		requireTabLabel(t, panel, "Waiting for the Switch…")
		require.Equal(t, initial, layout())
		job.Phase, job.Written, job.Total, job.Progress.Item = "commit", 0, 0, ""
		render(true)
		requireTabLabel(t, panel, "Registering title")
		require.Equal(t, initial, layout())
		require.True(t, cancel.Disabled())
		job.State, job.Message = "complete", "Title installed"
		render(true)
		requireTabLabel(t, panel, "Title installed")
		requireToolProgressHidden(t, panel)
		require.Less(t, panel.MinSize().Height, progressHeight)
	}
}

func TestSwitchCanceledJobsReplaceProgressWithDismissibleFeedback(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newNXKitTheme())
	for _, tc := range []struct {
		action, title string
		fromDesktop   bool
	}{
		{action: "install", title: "Install canceled", fromDesktop: true},
		{action: "copy-folder", title: "Folder transfer canceled"},
		{action: "save-restore", title: "Save restore canceled"},
	} {
		t.Run(tc.action, func(t *testing.T) {
			tools, pane := &switchTools{}, &fileToolPane{}
			var panel fyne.CanvasObject
			if tc.action == "save-restore" {
				panel = tools.saveJobFeedback(pane)
			} else {
				panel = tools.jobFeedback(pane, tc.action != "install")
			}
			job := switchlink.Job{ID: 1, Action: tc.action, Name: "example", State: "running"}
			render := func() { tools.render[0](switchlink.Snapshot{Job: job, Connected: true}) }
			render()
			cancel := findVisibleButtonByText(t, panel, "Cancel")
			require.False(t, cancel.Disabled())
			if tc.fromDesktop {
				job.Canceling = true
				render()
				requireTabLabel(t, panel, "Canceling…")
				require.True(t, cancel.Disabled())
				job.Message = "Install canceled. Storage cleanup was incomplete."
			}
			job.State, job.Canceling = "canceled", false
			render()
			requireTabLabel(t, panel, tc.title)
			if tc.fromDesktop {
				requireTabLabel(t, panel, "Storage cleanup was incomplete.")
			}
			require.Equal(t, toolCanceled, pane.job.phase)
			requireToolProgressHidden(t, panel)
			var icon *widget.Icon
			visitTabWidgets(panel, func(object fyne.CanvasObject) {
				if status, ok := object.(*widget.Icon); ok {
					icon = status
				}
			})
			require.NotNil(t, icon)
			require.Equal(t, theme.ColorNameWarning, icon.Resource.(*theme.ThemedResource).ThemeColorName())
			test.Tap(findVisibleButtonByText(t, panel, "Dismiss"))
			require.False(t, panel.Visible())
			require.Nil(t, pane.job)
			render()
			require.False(t, panel.Visible(), "polling must not bring the dismissed result back")
			job.ID++
			render()
			requireTabLabel(t, panel, tc.title)
		})
	}
}

func requireToolProgressHidden(t *testing.T, panel fyne.CanvasObject) {
	t.Helper()
	visitTabWidgets(panel, func(object fyne.CanvasObject) {
		switch object := object.(type) {
		case *widget.ProgressBar, *widget.ProgressBarInfinite:
			t.Error("the finished job still shows a progress bar")
		case *widget.Button:
			require.NotEqual(t, "Cancel", object.Text)
		}
	})
}

func TestSwitchCopyResultsKeepWarningsAndErrorsDistinct(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newNXKitTheme())
	tools, pane := &switchTools{}, &fileToolPane{}
	panel := tools.jobFeedback(pane, true)
	job := switchlink.Job{ID: 1, Action: "copy-folder", Name: "example", State: "partial",
		Message: "Folder saved, but the Switch could not set its archive bit"}
	tools.render[0](switchlink.Snapshot{Job: job, Connected: true})
	requireTabLabel(t, panel, "Folder transfer completed with warning")
	requireTabLabel(t, panel, job.Message)
	require.Equal(t, "Completed with warning", pane.job.activityStatus())
	test.Tap(findVisibleButtonByText(t, panel, "Dismiss"))

	job.ID, job.State, job.Message = 2, "failed", "USB disconnected before the Switch confirmed the result."
	tools.render[0](switchlink.Snapshot{Job: job})
	requireTabLabel(t, panel, "Folder transfer failed")
	requireTabLabel(t, panel, job.Message)
	require.Equal(t, "Failed", pane.job.activityStatus())
}

func TestSwitchProgressUsesExistingMonospaceForReadouts(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newNXKitTheme())
	style := switchProgressValue().TextStyle
	require.True(t, style.Monospace)
	require.False(t, switchProgressLabel("Writing content").TextStyle.Monospace)
	require.Equal(t, theme.DefaultTheme().Font(style), theme.Font(style))
	require.Equal(t, theme.DefaultTheme().Font(fyne.TextStyle{}), theme.Font(fyne.TextStyle{}))
	require.Equal(t, fyne.MeasureText("11:11:11", 13, style).Width, fyne.MeasureText("99:59:59", 13, style).Width)
}

func TestSwitchCopyProgressShowsMeasuredIdleRate(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newNXKitTheme())
	tools := &switchTools{}
	panel := tools.jobFeedback(&fileToolPane{}, true)
	tools.render[0](switchlink.Snapshot{Connected: true, Job: switchlink.Job{
		ID: 1, Action: "copy-folder", State: "running", Phase: "copy-folder", Name: "split",
		Total: 8 << 20, Written: 1 << 20,
		Progress: switchlink.JobProgress{Reported: true, Elapsed: 2, ReceiveRate: 2 << 20},
	}})
	requireTabLabel(t, panel, "SD write")
	requireTabLabel(t, panel, "0 B/s")
	requireTabLabel(t, panel, progressRate(2<<20, true))
}
