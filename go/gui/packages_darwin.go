package gui

/*
#cgo CFLAGS: -x objective-c -fblocks
#cgo LDFLAGS: -framework Cocoa
#import <Cocoa/Cocoa.h>

static char *choosePackages(void) {
    __block char *result = NULL;
    void (^show)(void) = ^{
        @autoreleasepool {
            NSOpenPanel *panel = [NSOpenPanel openPanel];
            panel.title = @"Add games and updates";
            panel.prompt = @"Add";
            panel.allowsMultipleSelection = YES;
            panel.allowedFileTypes = @[@"nsp", @"nsz", @"xci", @"xcz", @"00"];
            if ([panel runModal] != NSModalResponseOK) return;
            NSMutableArray *paths = [NSMutableArray array];
            for (NSURL *url in panel.URLs) [paths addObject:url.path];
            NSData *data = [NSJSONSerialization dataWithJSONObject:paths options:0 error:nil];
            result = strndup(data.bytes, data.length);
        }
    };
    if ([NSThread isMainThread]) show();
    else dispatch_sync(dispatch_get_main_queue(), show);
    return result;
}
*/
import "C"
import (
	"encoding/json"
	"unsafe"
)

func nativeOpenPackages() ([]string, error) {
	data := C.choosePackages()
	if data == nil {
		return nil, nil
	}
	defer C.free(unsafe.Pointer(data))
	var paths []string
	err := json.Unmarshal([]byte(C.GoString(data)), &paths)
	return paths, err
}
