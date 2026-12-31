package dialog

import (
	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"github.com/feherkaroly/vc/internal/theme"
)

// formatBox is a custom widget that draws a short list of options directly
// to screen: the F2 format dialog and the SFTP key picker.
type formatBox struct {
	*tview.Box
	title    string
	boxW     int
	formats  []string
	selected int
	callback func(int) // index into formats
	onCancel func()
}

// boxRect returns the top-left corner and height of the centered box.
func (f *formatBox) boxRect() (bx, by, boxH int) {
	x, y, width, _ := f.GetInnerRect()
	boxH = len(f.formats) + 2
	bx = x + (width-f.boxW)/2
	_, _, _, totalH := f.Box.GetRect()
	by = y + (totalH-boxH)/2
	return
}

func (f *formatBox) Draw(screen tcell.Screen) {
	boxW := f.boxW
	bx, by, boxH := f.boxRect()

	// Draw border
	for row := 0; row < boxH; row++ {
		for col := 0; col < boxW; col++ {
			ch := ' '
			fg := theme.ColorDialogBorder
			bg := theme.ColorDialogBg

			if row == 0 || row == boxH-1 {
				if col == 0 {
					if row == 0 {
						ch = '┌'
					} else {
						ch = '└'
					}
				} else if col == boxW-1 {
					if row == 0 {
						ch = '┐'
					} else {
						ch = '┘'
					}
				} else {
					ch = '─'
				}
			} else if col == 0 || col == boxW-1 {
				ch = '│'
			} else {
				fg = theme.ColorDialogFg
			}

			screen.SetContent(bx+col, by+row, ch, nil,
				tcell.StyleDefault.Foreground(fg).Background(bg))
		}
	}

	// Draw title
	title := []rune(f.title)
	tx := bx + (boxW-len(title))/2
	for i, ch := range title {
		screen.SetContent(tx+i, by, ch, nil,
			tcell.StyleDefault.Foreground(theme.ColorHeaderFg).Background(theme.ColorDialogBg))
	}

	// Draw items
	for i, format := range f.formats {
		iy := by + 1 + i
		fg := theme.ColorDialogFg
		bg := theme.ColorDialogBg
		if i == f.selected {
			fg = theme.ColorDialogBg
			bg = theme.ColorDialogFg
		}

		for col := 1; col < boxW-1; col++ {
			screen.SetContent(bx+col, iy, ' ', nil,
				tcell.StyleDefault.Foreground(fg).Background(bg))
		}

		for j, ch := range []rune(format) {
			if j < boxW-4 {
				screen.SetContent(bx+2+j, iy, ch, nil,
					tcell.StyleDefault.Foreground(fg).Background(bg))
			}
		}
	}
}

func (f *formatBox) InputHandler() func(event *tcell.EventKey, setFocus func(p tview.Primitive)) {
	return f.WrapInputHandler(func(event *tcell.EventKey, setFocus func(p tview.Primitive)) {
		switch event.Key() {
		case tcell.KeyDown:
			f.selected++
			if f.selected >= len(f.formats) {
				f.selected = 0
			}
		case tcell.KeyUp:
			f.selected--
			if f.selected < 0 {
				f.selected = len(f.formats) - 1
			}
		case tcell.KeyEnter:
			f.callback(f.selected)
		case tcell.KeyEscape:
			f.onCancel()
		case tcell.KeyRune:
			idx := int(event.Rune() - '1')
			if idx >= 0 && idx < len(f.formats) {
				f.callback(idx)
			}
		}
	})
}

func (f *formatBox) MouseHandler() func(action tview.MouseAction, event *tcell.EventMouse, setFocus func(p tview.Primitive)) (consumed bool, capture tview.Primitive) {
	return f.WrapMouseHandler(func(action tview.MouseAction, event *tcell.EventMouse, setFocus func(p tview.Primitive)) (consumed bool, capture tview.Primitive) {
		if action != tview.MouseLeftClick {
			return false, nil
		}
		mx, my := event.Position()
		boxW := f.boxW
		bx, by, boxH := f.boxRect()

		// Check if click is inside the box content area
		row := my - by - 1
		if mx > bx && mx < bx+boxW-1 && row >= 0 && row < len(f.formats) {
			f.callback(row)
			return true, nil
		}

		// Click outside → cancel
		if mx < bx || mx >= bx+boxW || my < by || my >= by+boxH {
			f.onCancel()
			return true, nil
		}

		return true, nil
	})
}

// ShowFormatDialog displays a format selection dialog for compression.
func ShowFormatDialog(pages *tview.Pages, singleFile bool, isEnc bool, isArchive bool, callback func(format string), onCancel func()) {
	var formats []string
	if singleFile && isArchive {
		formats = []string{"extract", "encrypt"}
	} else {
		formats = []string{"zip", "tar", "tar.gz"}
		if singleFile && isEnc {
			formats = append(formats, "decrypt")
		} else if singleFile && !isEnc {
			formats = append(formats, "encrypt")
		}
	}

	fb := &formatBox{
		Box:      tview.NewBox(),
		title:    " Format ",
		boxW:     20,
		formats:  formats,
		selected: 0,
		callback: func(i int) { callback(formats[i]) },
		onCancel: onCancel,
	}

	pages.AddPage("format", fb, true, true)
}

// ShowKeyDialog asks which of a server's keys to connect with (page
// "keypick"). The labels are numbered, so 1..9 pick directly; selected is the
// preselected row.
func ShowKeyDialog(pages *tview.Pages, labels []string, selected int, callback func(idx int), onCancel func()) {
	title := " Key "
	items := make([]string, len(labels))
	boxW := 20
	for i, l := range labels {
		items[i] = string(rune('1'+i)) + " " + l
		if i >= 9 {
			items[i] = "  " + l
		}
		if w := len([]rune(items[i])) + 4; w > boxW {
			boxW = w
		}
	}
	if selected < 0 || selected >= len(items) {
		selected = 0
	}

	fb := &formatBox{
		Box:      tview.NewBox(),
		title:    title,
		boxW:     boxW,
		formats:  items,
		selected: selected,
		callback: callback,
		onCancel: onCancel,
	}

	pages.AddPage("keypick", fb, true, true)
}
