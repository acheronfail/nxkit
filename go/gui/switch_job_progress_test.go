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

func TestSwitchCanceledJobsReplaceProgressWithDismissibleFeedback(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newNXKitTheme())
	for _, tc := range []struct {
		action, title string
		fromDesktop   bool
	}{
		{action: "copy-folder", title: "Folder transfer canceled", fromDesktop: true},
		{action: "save-restore", title: "Save restore canceled"},
	} {
		t.Run(tc.action, func(t *testing.T) {
			tools, pane := &switchTools{}, &fileToolPane{}
			var panel fyne.CanvasObject
			if tc.action == "save-restore" {
				panel = tools.saveJobFeedback(pane)
			} else {
				panel = tools.fileFeedback(pane)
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
				job.Message = "Folder transfer canceled. Storage cleanup was incomplete."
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
	panel := tools.fileFeedback(pane)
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
	panel := tools.fileFeedback(&fileToolPane{})
	tools.render[0](switchlink.Snapshot{Connected: true, Job: switchlink.Job{
		ID: 1, Action: "copy-folder", State: "running", Phase: "copy-folder", Name: "split",
		Total: 8 << 20, Written: 1 << 20,
		Progress: switchlink.JobProgress{Reported: true, Elapsed: 2, ReceiveRate: 2 << 20},
	}})
	test.Tap(findVisibleButtonByText(t, panel, "Transfer details"))
	requireTabLabel(t, panel, "SD write")
	requireTabLabel(t, panel, "0 B/s")
	requireTabLabel(t, panel, progressRate(2<<20, true))
}
