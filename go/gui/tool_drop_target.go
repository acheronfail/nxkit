package gui

import "fyne.io/fyne/v2"

type toolDropTarget struct {
	region    fyne.CanvasObject
	onDrop    func(string)
	onFiles   func([]string)
	onInvalid func(string)
}

func newToolDropTarget(region fyne.CanvasObject, onDrop func(string)) *toolDropTarget {
	return &toolDropTarget{region: region, onDrop: onDrop}
}

func positionInObject(position fyne.Position, region fyne.CanvasObject) bool {
	app := fyne.CurrentApp()
	if app == nil || region == nil || !region.Visible() {
		return false
	}
	origin := app.Driver().AbsolutePositionForObject(region)
	size := region.Size()
	return position.X >= origin.X &&
		position.X < origin.X+size.Width &&
		position.Y >= origin.Y &&
		position.Y < origin.Y+size.Height
}

func (t *toolDropTarget) drop(path string) {
	if t.onDrop != nil {
		t.onDrop(path)
	}
}

func handleToolDrop(position fyne.Position, uris []fyne.URI, targets []*toolDropTarget) {
	var target *toolDropTarget
	for _, candidate := range targets {
		if candidate != nil && positionInObject(position, candidate.region) {
			target = candidate
			break
		}
	}
	if target == nil {
		return
	}
	if len(uris) > 1 && target.onFiles != nil {
		paths := make([]string, 0, len(uris))
		for _, uri := range uris {
			if uri == nil || uri.Scheme() != "file" {
				if target.onInvalid != nil {
					target.onInvalid("Drop local files or use the file picker.")
				}
				return
			}
			paths = append(paths, uri.Path())
		}
		target.onFiles(paths)
		return
	}
	if len(uris) != 1 || uris[0] == nil {
		if target.onInvalid != nil {
			target.onInvalid("Drop one item at a time.")
		}
		return
	}
	uri := uris[0]
	if uri.Scheme() != "file" {
		if target.onInvalid != nil {
			target.onInvalid("Drop a local file or use the file picker.")
		}
		return
	}
	target.drop(uri.Path())
}
