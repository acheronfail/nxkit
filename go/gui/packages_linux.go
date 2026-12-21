package gui

/*
#cgo pkg-config: gtk+-3.0
#include <gtk/gtk.h>

static GSList *choosePackages(void) {
    GtkWidget *dialog = gtk_file_chooser_dialog_new("Add games and updates", NULL,
        GTK_FILE_CHOOSER_ACTION_OPEN, "Cancel", GTK_RESPONSE_CANCEL, "Add", GTK_RESPONSE_ACCEPT, NULL);
    GtkFileChooser *chooser = GTK_FILE_CHOOSER(dialog);
    gtk_file_chooser_set_select_multiple(chooser, TRUE);
    GtkFileFilter *filter = gtk_file_filter_new();
    gtk_file_filter_set_name(filter, "Switch packages");
    const char *patterns[] = {"*.nsp", "*.nsz", "*.xci", "*.xcz", "*.NSP", "*.NSZ", "*.XCI", "*.XCZ", "*.00", "00", NULL};
    for (int i = 0; patterns[i]; i++) gtk_file_filter_add_pattern(filter, patterns[i]);
    gtk_file_chooser_add_filter(chooser, filter);
    GtkFileFilter *all = gtk_file_filter_new();
    gtk_file_filter_set_name(all, "All files");
    gtk_file_filter_add_pattern(all, "*");
    gtk_file_chooser_add_filter(chooser, all);
    GSList *paths = NULL;
    if (gtk_dialog_run(GTK_DIALOG(dialog)) == GTK_RESPONSE_ACCEPT)
        paths = gtk_file_chooser_get_filenames(chooser);
    gtk_widget_destroy(dialog);
    while (gtk_events_pending()) gtk_main_iteration();
    return paths;
}
static void freePaths(GSList *paths) { g_slist_free_full(paths, g_free); }
*/
import "C"
import (
	"errors"
	"runtime"
	"unsafe"
)

func nativeOpenPackages() ([]string, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if C.gtk_init_check(nil, nil) == 0 {
		return nil, errors.New("could not open the file picker")
	}
	files := C.choosePackages()
	defer C.freePaths(files)
	var paths []string
	for f := files; f != nil; f = f.next {
		paths = append(paths, C.GoString((*C.char)(unsafe.Pointer(f.data))))
	}
	return paths, nil
}
