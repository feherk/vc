package app

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"golang.org/x/crypto/argon2"

	"github.com/feherkaroly/vc/internal/config"
	"github.com/feherkaroly/vc/internal/dialog"
	"github.com/feherkaroly/vc/internal/fileops"
	"github.com/feherkaroly/vc/internal/fnbar"
	"github.com/feherkaroly/vc/internal/menu"
	"github.com/feherkaroly/vc/internal/model"
	"github.com/feherkaroly/vc/internal/panel"
	"github.com/feherkaroly/vc/internal/platform"
	"github.com/feherkaroly/vc/internal/vfs"
	"github.com/feherkaroly/vc/internal/viewer"
)

// App is the main application struct that ties everything together.
type App struct {
	TviewApp *tview.Application
	Pages    *tview.Pages

	LeftPanel  *panel.Panel
	RightPanel *panel.Panel

	MenuBar *menu.MenuBar
	FnBar   *fnbar.FnBar
	ConnMgr *vfs.ConnMgr

	activePanel int // 0 = left, 1 = right
	spinners    []*spinner
	spinnerSeq  int
	MenuActive  bool
	ModalOpen   bool

	lastClickTime  time.Time
	lastClickRow   int
	lastClickTable *tview.Table

	activeDropdown   *menu.Dropdown
	searchTimer      *time.Timer
	CopyPreserveMode bool
}

var Version string

// New creates and initializes the application.
func New(leftPath, rightPath string) *App {
	a := &App{
		TviewApp: tview.NewApplication(),
		ConnMgr:  vfs.NewConnMgr(),
	}

	a.LeftPanel = panel.NewPanel(leftPath, vfs.NewLocalFS())
	a.RightPanel = panel.NewPanel(rightPath, vfs.NewLocalFS())
	a.MenuBar = menu.NewMenuBar()
	a.MenuBar.Version = Version
	a.FnBar = fnbar.New()

	cfg := config.Load()
	a.LeftPanel.Mode = panel.DisplayMode(cfg.LeftPanel.Mode)
	a.LeftPanel.SortMode = panel.SortMode(cfg.LeftPanel.SortMode)
	a.RightPanel.Mode = panel.DisplayMode(cfg.RightPanel.Mode)
	a.RightPanel.SortMode = panel.SortMode(cfg.RightPanel.SortMode)
	a.CopyPreserveMode = cfg.CopyPreserveMode
	a.LeftPanel.Refresh()
	a.RightPanel.Refresh()

	a.buildLayout()

	a.activePanel = cfg.ActivePanel
	if a.activePanel == 1 {
		a.LeftPanel.SetActive(false)
		a.RightPanel.SetActive(true)
	} else {
		a.activePanel = 0
		a.LeftPanel.SetActive(true)
		a.RightPanel.SetActive(false)
	}

	a.TviewApp.EnableMouse(true)

	a.MenuBar.OnClick = func(idx int) {
		if a.ModalOpen {
			return
		}
		a.MenuBar.Selected = idx
		a.ActivateMenu()
		go a.TviewApp.QueueUpdateDraw(func() {})
	}

	a.FnBar.OnClick = func(fn int) {
		if a.ModalOpen || a.MenuActive {
			return
		}
		switch fn {
		case 1:
			a.ShowHelpDialog()
		case 2:
			a.CompressFiles()
		case 3:
			a.ViewFile()
		case 4:
			a.EditFile()
		case 5:
			a.CopyFiles()
		case 6:
			a.MoveFiles()
		case 7:
			a.MakeDir()
		case 8:
			a.DeleteFiles()
		case 9:
			if a.activePanel == 1 {
				a.MenuBar.Selected = 3
			} else {
				a.MenuBar.Selected = 0
			}
			a.ActivateMenu()
		case 10:
			a.SaveConfig()
			a.TviewApp.Stop()
		}
		go a.TviewApp.QueueUpdateDraw(func() {})
	}

	a.SetupKeyBindings()
	a.TviewApp.SetFocus(a.activeTable())

	return a
}

func (a *App) buildLayout() {
	panelFlex := tview.NewFlex().SetDirection(tview.FlexColumn).
		AddItem(a.LeftPanel.Box, 0, 1, true).
		AddItem(a.RightPanel.Box, 0, 1, false)

	mainFlex := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(a.MenuBar, 1, 0, false).
		AddItem(panelFlex, 0, 1, true).
		AddItem(a.FnBar, 1, 0, false)

	a.Pages = tview.NewPages().
		AddPage("main", mainFlex, true, true)
}

// Run starts the application.
func (a *App) Run() error {
	defer a.ConnMgr.DisconnectAll()
	saved := a.activePanel
	a.TviewApp.SetRoot(a.Pages, true)
	a.activePanel = saved
	a.TviewApp.SetFocus(a.activeTable())
	a.updatePanelStates()
	// Re-render panels after first draw when actual dimensions are available
	// (GetInnerRect returns 0 before first draw, Brief mode needs real height)
	go a.TviewApp.QueueUpdateDraw(func() {
		a.LeftPanel.Render()
		a.RightPanel.Render()
	})
	return a.TviewApp.Run()
}

// GetActivePanel returns the currently focused panel.
func (a *App) GetActivePanel() *panel.Panel {
	if a.activePanel == 0 {
		return a.LeftPanel
	}
	return a.RightPanel
}

// GetInactivePanel returns the non-focused panel.
func (a *App) GetInactivePanel() *panel.Panel {
	if a.activePanel == 0 {
		return a.RightPanel
	}
	return a.LeftPanel
}

func (a *App) activeTable() *tview.Table {
	return a.GetActivePanel().Table
}

func (a *App) focusActiveTable() {
	a.TviewApp.SetFocus(a.activeTable())
}

// showDialog adds a dialog page and focuses it.
func (a *App) showDialog(name string, p tview.Primitive) {
	a.ModalOpen = true
	a.Pages.AddPage(name, p, true, true)
	a.TviewApp.SetFocus(p)
}

// closeDialog removes a dialog page and restores focus to the correct panel.
func (a *App) closeDialog(name string) {
	saved := a.activePanel
	a.Pages.RemovePage(name)
	a.ModalOpen = false
	a.activePanel = saved
	a.focusActiveTable()
	a.updatePanelStates()
}

// ViewFile opens the F3 file viewer. For .zip files it shows the archive contents.
func (a *App) ViewFile() {
	p := a.GetActivePanel()
	e := p.CurrentEntry()
	if e == nil || e.IsDir {
		return
	}

	path := p.FS.Join(p.Path, e.Name)

	if strings.HasSuffix(strings.ToLower(e.Name), ".zip") {
		if p.IsRemote() {
			a.showRemoteError("View zip")
			return
		}
		a.viewZipContents(path)
		return
	}

	if p.IsRemote() {
		// Remote file: read via VFS and display as text
		data, err := p.FS.ReadFile(path)
		if err != nil {
			dialog.ShowError(a.Pages, "Read error: "+err.Error(), func() {
				a.closeDialog("error")
			})
			a.ModalOpen = true
			a.TviewApp.SetFocus(a.Pages)
			return
		}
		v := viewer.NewFromText(path, string(data))
		v.SetDoneFunc(func() {
			a.closeDialog("viewer")
		})
		a.showDialog("viewer", v)
		return
	}

	v := viewer.New(path)

	v.SetDoneFunc(func() {
		a.closeDialog("viewer")
	})

	a.showDialog("viewer", v)
}

// viewZipContents shows the file listing of a zip archive.
func (a *App) viewZipContents(path string) {
	r, err := zip.OpenReader(path)
	if err != nil {
		dialog.ShowError(a.Pages, "Cannot open zip: "+err.Error(), func() {
			a.closeDialog("error")
		})
		a.ModalOpen = true
		a.TviewApp.SetFocus(a.Pages)
		return
	}
	defer r.Close()

	var buf strings.Builder
	buf.WriteString(fmt.Sprintf("Archive: %s\n", filepath.Base(path)))
	buf.WriteString(fmt.Sprintf("%-12s %-20s %s\n", "Size", "Modified", "Name"))
	buf.WriteString(strings.Repeat("─", 70) + "\n")

	var totalSize uint64
	for _, f := range r.File {
		totalSize += f.UncompressedSize64
		buf.WriteString(fmt.Sprintf("%-12d %-20s %s\n",
			f.UncompressedSize64,
			f.Modified.Format("2006-01-02 15:04:05"),
			f.Name))
	}
	buf.WriteString(strings.Repeat("─", 70) + "\n")
	buf.WriteString(fmt.Sprintf("%d file(s), %d bytes total\n", len(r.File), totalSize))

	v := viewer.NewFromText(path, buf.String())
	v.SetDoneFunc(func() {
		a.closeDialog("viewer")
	})
	a.showDialog("viewer", v)
}

// CompressFiles handles F2 — compress selected items into zip/tar/tar.gz archive,
// or encrypt/decrypt a single file.
func (a *App) CompressFiles() {
	p := a.GetActivePanel()
	entries := p.GetSelectedOrCurrent()
	if len(entries) == 0 {
		return
	}
	// Remote panels: only encrypt/decrypt work through the VFS (they process the
	// whole file in memory); compress/extract need the local disk.
	if p.IsRemote() && (len(entries) != 1 || entries[0].IsDir) {
		a.showRemoteError("Compress")
		return
	}

	desc := entryNames(entries)

	singleFile := len(entries) == 1 && !entries[0].IsDir
	isEnc := singleFile && strings.HasSuffix(strings.ToLower(entries[0].Name), ".enc")
	lower := strings.ToLower(entries[0].Name)
	isArchive := singleFile && (strings.HasSuffix(lower, ".zip") ||
		strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz") ||
		strings.HasSuffix(lower, ".tar"))

	dialog.ShowFormatDialog(a.Pages, singleFile, isEnc, isArchive, func(format string) {
		a.closeDialog("format")

		if format == "extract" {
			if p.IsRemote() {
				a.showRemoteError("Extract")
				return
			}
			srcPath := filepath.Join(p.Path, entries[0].Name)
			destDir := uniqueExtractDir(p.Path, entries[0].Name)
			a.runWithSpinner(entries[0].Name, func() error {
				if err := os.MkdirAll(destDir, 0755); err != nil {
					return err
				}
				lower := strings.ToLower(entries[0].Name)
				if strings.HasSuffix(lower, ".zip") {
					return extractZip(srcPath, destDir)
				}
				return extractTar(srcPath, destDir)
			})
			return
		}

		if format == "encrypt" {
			fsys := p.FS
			srcPath := fsys.Join(p.Path, entries[0].Name)
			dialog.ShowPasswordDialog(a.Pages, "Encrypt", true, func(password string) {
				a.closeDialog("password")
				dstName := fmt.Sprintf("enc_%d.enc", time.Now().Unix())
				dstPath := fsys.Join(p.Path, dstName)
				a.runWithSpinner(dstName, func() error {
					return encryptFile(fsys, srcPath, dstPath, password)
				})
			}, func() {
				a.closeDialog("password")
			})
			a.ModalOpen = true
			a.TviewApp.SetFocus(a.Pages)
			return
		}

		if format == "decrypt" {
			fsys := p.FS
			srcPath := fsys.Join(p.Path, entries[0].Name)
			dialog.ShowPasswordDialog(a.Pages, "Decrypt", false, func(password string) {
				a.closeDialog("password")
				a.runWithSpinner(entries[0].Name, func() error {
					_, err := decryptFile(fsys, srcPath, p.Path, password)
					return err
				})
			}, func() {
				a.closeDialog("password")
			})
			a.ModalOpen = true
			a.TviewApp.SetFocus(a.Pages)
			return
		}

		if p.IsRemote() {
			a.showRemoteError("Compress")
			return
		}

		var ext string
		switch format {
		case "tar":
			ext = ".tar"
		case "tar.gz":
			ext = ".tar.gz"
		default:
			ext = ".zip"
		}

		var baseName string
		if p.Selection.Count() > 0 {
			baseName = fmt.Sprintf("archiv_%d", time.Now().UnixNano())
		} else {
			baseName = entries[0].Name
			if e := filepath.Ext(baseName); e != "" {
				baseName = strings.TrimSuffix(baseName, e)
			}
		}
		archiveName := baseName + ext

		dialog.ShowInput(a.Pages, "Compress", "Compress "+desc+" to:", archiveName, func(name string) {
			a.closeDialog("input")
			if name == "" {
				return
			}

			srcDir := p.Path
			archivePath := filepath.Join(srcDir, name)

			stopSpinner := a.startSpinner(name)

			go func() {
				var err error
				switch format {
				case "tar":
					err = createTar(archivePath, srcDir, entries, false)
				case "tar.gz":
					err = createTar(archivePath, srcDir, entries, true)
				default:
					err = createZip(archivePath, srcDir, entries)
				}
				a.TviewApp.QueueUpdateDraw(func() {
					saved := a.activePanel
					stopSpinner()
					a.activePanel = saved
					a.focusActiveTable()
					a.updatePanelStates()
					if err != nil {
						dialog.ShowError(a.Pages, "Compress error: "+err.Error(), func() {
							a.closeDialog("error")
						})
						a.ModalOpen = true
						a.TviewApp.SetFocus(a.Pages)
						return
					}
					p.Selection.Clear()
					p.Refresh()
					a.GetInactivePanel().Refresh()
				})
			}()
		}, func() {
			a.closeDialog("input")
		})
		a.ModalOpen = true
		a.TviewApp.SetFocus(a.Pages)
	}, func() {
		a.closeDialog("format")
	})
	a.ModalOpen = true
	a.TviewApp.SetFocus(a.Pages)
}

// createZip creates a zip archive at zipPath containing the given entries from baseDir.
func createZip(zipPath, baseDir string, entries []model.FileEntry) error {
	f, err := os.Create(zipPath)
	if err != nil {
		return err
	}
	defer f.Close()

	w := zip.NewWriter(f)

	for _, entry := range entries {
		srcPath := filepath.Join(baseDir, entry.Name)
		if entry.IsDir {
			err = addDirToZip(w, srcPath, entry.Name)
		} else {
			err = addFileToZip(w, srcPath, entry.Name)
		}
		if err != nil {
			w.Close()
			return err
		}
	}
	// Close errors (e.g. disk full) would otherwise leave a truncated archive unnoticed
	if err := w.Close(); err != nil {
		return err
	}
	return f.Close()
}

func addFileToZip(w *zip.Writer, filePath, nameInZip string) error {
	f, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return err
	}

	header, err := zip.FileInfoHeader(info)
	if err != nil {
		return err
	}
	header.Name = nameInZip
	header.Method = zip.Deflate

	writer, err := w.CreateHeader(header)
	if err != nil {
		return err
	}

	_, err = io.Copy(writer, f)
	return err
}

func addDirToZip(w *zip.Writer, dirPath, prefix string) error {
	return filepath.Walk(dirPath, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}

		// Skip symlinks
		if info.Mode()&os.ModeSymlink != 0 {
			return nil
		}

		rel, err := filepath.Rel(filepath.Dir(dirPath), path)
		if err != nil {
			return err
		}

		if info.IsDir() {
			_, err = w.Create(rel + "/")
			return err
		}

		// Skip non-regular files
		if !info.Mode().IsRegular() {
			return nil
		}

		return addFileToZip(w, path, rel)
	})
}

// createTar creates a tar (or tar.gz if compress=true) archive at tarPath.
func createTar(tarPath, baseDir string, entries []model.FileEntry, compress bool) error {
	f, err := os.Create(tarPath)
	if err != nil {
		return err
	}
	defer f.Close()

	var tw *tar.Writer
	var gw *gzip.Writer
	if compress {
		gw = gzip.NewWriter(f)
		tw = tar.NewWriter(gw)
	} else {
		tw = tar.NewWriter(f)
	}

	for _, entry := range entries {
		srcPath := filepath.Join(baseDir, entry.Name)
		if entry.IsDir {
			err = addDirToTar(tw, srcPath, entry.Name)
		} else {
			err = addFileToTar(tw, srcPath, entry.Name)
		}
		if err != nil {
			tw.Close()
			if gw != nil {
				gw.Close()
			}
			return err
		}
	}
	// Close errors (e.g. disk full) would otherwise leave a truncated archive unnoticed
	if err := tw.Close(); err != nil {
		return err
	}
	if gw != nil {
		if err := gw.Close(); err != nil {
			return err
		}
	}
	return f.Close()
}

func addFileToTar(tw *tar.Writer, filePath, nameInTar string) error {
	f, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return err
	}

	header, err := tar.FileInfoHeader(info, "")
	if err != nil {
		return err
	}
	header.Name = nameInTar

	if err := tw.WriteHeader(header); err != nil {
		return err
	}

	_, err = io.Copy(tw, f)
	return err
}

func addDirToTar(tw *tar.Writer, dirPath, prefix string) error {
	return filepath.Walk(dirPath, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}

		if info.Mode()&os.ModeSymlink != 0 {
			return nil
		}

		rel, err := filepath.Rel(filepath.Dir(dirPath), path)
		if err != nil {
			return err
		}

		if info.IsDir() {
			header, err := tar.FileInfoHeader(info, "")
			if err != nil {
				return err
			}
			header.Name = rel + "/"
			return tw.WriteHeader(header)
		}

		if !info.Mode().IsRegular() {
			return nil
		}

		return addFileToTar(tw, path, rel)
	})
}

// OpenFile opens the current file with the system default application.
func (a *App) OpenFile() {
	p := a.GetActivePanel()
	if p.IsRemote() {
		a.showRemoteError("Open")
		return
	}
	e := p.CurrentEntry()
	if e == nil || e.IsDir {
		return
	}
	path := filepath.Join(p.Path, e.Name)
	switch runtime.GOOS {
	case "darwin":
		exec.Command("open", path).Start()
	case "windows":
		exec.Command("cmd", "/c", "start", "", path).Start()
	default:
		exec.Command("xdg-open", path).Start()
	}
}

// EditFile opens the file in $EDITOR using Suspend.
func (a *App) EditFile() {
	p := a.GetActivePanel()
	if p.IsRemote() {
		a.showRemoteError("Edit")
		return
	}
	e := p.CurrentEntry()
	if e == nil || e.IsDir {
		return
	}

	editor := os.Getenv("EDITOR")
	if editor == "" {
		editor = "vi"
	}

	path := filepath.Join(p.Path, e.Name)

	a.TviewApp.Suspend(func() {
		cmd := exec.Command(editor, path)
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		cmd.Run()
	})

	p.Refresh()
}

// CopyFiles handles F5.
func (a *App) CopyFiles() {
	src := a.GetActivePanel()
	dst := a.GetInactivePanel()
	entries := src.GetSelectedOrCurrent()
	if len(entries) == 0 {
		return
	}

	desc := entryNames(entries)
	srcFS := src.FS
	dstFS := dst.FS

	dialog.ShowInput(a.Pages, "Copy", "Copy "+desc+" to:", dst.Path, func(target string) {
		a.closeDialog("input")
		if target == "" {
			return
		}

		// Relative path → resolve from destination panel
		if !filepath.IsAbs(target) && dstFS.IsLocal() {
			target = filepath.Join(src.Path, target)
		}

		a.runWithSpinnerOverwrite("Copying "+desc, dstFS, entries,
			func(entry model.FileEntry) string {
				return dstFS.Join(target, entry.Name)
			},
			func(entry model.FileEntry) error {
				srcPath := srcFS.Join(src.Path, entry.Name)
				dstPath := dstFS.Join(target, entry.Name)
				return fileops.Copy(context.Background(), srcFS, srcPath, dstFS, dstPath, a.CopyPreserveMode, nil)
			})
	}, func() {
		a.closeDialog("input")
	})
	a.ModalOpen = true
	a.TviewApp.SetFocus(a.Pages)
}

// MoveFiles handles F6.
func (a *App) MoveFiles() {
	src := a.GetActivePanel()
	dst := a.GetInactivePanel()
	entries := src.GetSelectedOrCurrent()
	if len(entries) == 0 {
		return
	}

	desc := entryNames(entries)
	srcFS := src.FS
	dstFS := dst.FS

	defaultTarget := dst.Path
	if len(entries) == 1 {
		defaultTarget = dstFS.Join(dst.Path, entries[0].Name)
	}

	dialog.ShowInput(a.Pages, "Move/Rename", "Move "+desc+" to:", defaultTarget, func(target string) {
		a.closeDialog("input")
		if target == "" {
			return
		}

		// Relative path → resolve from source panel directory
		if !filepath.IsAbs(target) && dstFS.IsLocal() {
			target = filepath.Join(src.Path, target)
		}

		singleEntry := len(entries) == 1
		a.runWithSpinnerOverwrite("Moving "+desc, dstFS, entries,
			func(entry model.FileEntry) string {
				if singleEntry {
					return target
				}
				return dstFS.Join(target, entry.Name)
			},
			func(entry model.FileEntry) error {
				srcPath := srcFS.Join(src.Path, entry.Name)
				dstPath := target
				if !singleEntry {
					dstPath = dstFS.Join(target, entry.Name)
				}
				return fileops.Move(context.Background(), srcFS, srcPath, dstFS, dstPath, nil)
			})
	}, func() {
		a.closeDialog("input")
	})
	a.ModalOpen = true
	a.TviewApp.SetFocus(a.Pages)
}

// RenameFile handles Shift+F6 — simple in-place rename.
func (a *App) RenameFile() {
	p := a.GetActivePanel()
	entry := p.CurrentEntry()
	if entry == nil || entry.Name == ".." {
		return
	}

	dialog.ShowInput(a.Pages, "Rename", "Rename to:", entry.Name, func(newName string) {
		a.closeDialog("input")
		if newName == "" || newName == entry.Name {
			return
		}
		oldPath := p.FS.Join(p.Path, entry.Name)
		newPath := p.FS.Join(p.Path, newName)
		if err := p.FS.Rename(oldPath, newPath); err != nil {
			dialog.ShowError(a.Pages, "Rename error: "+err.Error(), func() {
				a.closeDialog("error")
			})
			a.ModalOpen = true
			a.TviewApp.SetFocus(a.Pages)
			return
		}
		p.Refresh()
		a.GetInactivePanel().Refresh()
	}, func() {
		a.closeDialog("input")
	})
	a.ModalOpen = true
	a.TviewApp.SetFocus(a.Pages)
}

// MakeDir handles F7.
func (a *App) MakeDir() {
	p := a.GetActivePanel()

	dialog.ShowInput(a.Pages, "Make Directory", "Create directory:", "", func(name string) {
		a.closeDialog("input")
		if name == "" {
			return
		}

		err := fileops.MkDir(p.FS, p.FS.Join(p.Path, name))
		if err != nil {
			dialog.ShowError(a.Pages, "MkDir error: "+err.Error(), func() {
				a.closeDialog("error")
			})
			a.ModalOpen = true
			a.TviewApp.SetFocus(a.Pages)
			return
		}

		p.Refresh()
	}, func() {
		a.closeDialog("input")
	})
	a.ModalOpen = true
	a.TviewApp.SetFocus(a.Pages)
}

// CreateSymlink creates symbolic links in the inactive panel for selected entries.
func (a *App) CreateSymlink() {
	src := a.GetActivePanel()
	dst := a.GetInactivePanel()

	if src.IsRemote() || dst.IsRemote() {
		a.showRemoteError("Symlink")
		return
	}

	entries := src.GetSelectedOrCurrent()
	if len(entries) == 0 {
		return
	}

	createLinks := func(names map[string]string) {
		for origName, linkName := range names {
			target := filepath.Join(src.Path, origName)
			linkPath := filepath.Join(dst.Path, linkName)
			if err := os.Symlink(target, linkPath); err != nil {
				dialog.ShowError(a.Pages, "Symlink error: "+err.Error(), func() {
					a.closeDialog("error")
				})
				a.ModalOpen = true
				a.TviewApp.SetFocus(a.Pages)
				return
			}
		}
		src.Selection.Clear()
		src.Refresh()
		dst.Refresh()
	}

	if len(entries) == 1 {
		dialog.ShowInput(a.Pages, "Symlink", "Create symlink as:", entries[0].Name, func(name string) {
			a.closeDialog("input")
			if name == "" {
				return
			}
			createLinks(map[string]string{entries[0].Name: name})
		}, func() {
			a.closeDialog("input")
		})
		a.ModalOpen = true
		a.TviewApp.SetFocus(a.Pages)
		return
	}

	// Multiple entries: create symlinks with original names
	names := make(map[string]string, len(entries))
	for _, e := range entries {
		names[e.Name] = e.Name
	}
	createLinks(names)
}

// ShowChmodDialog opens the file attributes (chmod/chown) dialog.
func (a *App) ShowChmodDialog() {
	p := a.GetActivePanel()
	entries := p.GetSelectedOrCurrent()
	if len(entries) == 0 {
		return
	}

	// Use the first entry for display; apply to all
	entry := entries[0]
	if entry.Name == ".." {
		return
	}

	filePath := p.FS.Join(p.Path, entry.Name)

	// Get file info
	fi, err := p.FS.Stat(filePath)
	if err != nil {
		dialog.ShowError(a.Pages, "Stat error: "+err.Error(), func() {
			a.closeDialog("error")
		})
		a.ModalOpen = true
		a.TviewApp.SetFocus(a.Pages)
		return
	}

	params := dialog.ChmodParams{
		Name:    entry.Name,
		Mode:    fi.Mode,
		IsDir:   fi.IsDir,
		IsLocal: p.FS.IsLocal(),
		Index:   0,
		Total:   len(entries),
	}

	// Get ownership info for local files
	if p.FS.IsLocal() {
		uid, gid, owner, group, err := dialog.GetFileOwnership(filePath)
		if err == nil {
			params.Owner = owner
			params.Group = group
			params.OwnerID = uid
			params.GroupID = gid
		}

		// Check for ACL support on directories
		if fi.IsDir && dialog.HasACLSupport() {
			params.HasACL = true
			if acl, err := dialog.GetDefaultACL(filePath); err == nil {
				params.ACL = acl
			}
		}
	}

	dialog.ShowChmodDialog(a.Pages, params, func(result dialog.ChmodResult) {
		a.closeDialog("chmod")
		if !result.Changed {
			return
		}

		chmodMode := result.Mode & (os.ModePerm | os.ModeSetuid | os.ModeSetgid | os.ModeSticky)
		ownerChanged := p.FS.IsLocal() && (result.Owner != params.Owner || result.Group != params.Group)
		aclChanged := p.FS.IsLocal() && params.HasACL && result.ACL != params.ACL

		var newUID, newGID int
		if ownerChanged {
			newUID, newGID = params.OwnerID, params.GroupID
			if result.Owner != params.Owner {
				newUID = lookupUID(result.Owner)
			}
			if result.Group != params.Group {
				newGID = lookupGID(result.Group)
			}
		}

		// applyToPath applies chmod/chown/ACL to a single path.
		applyToPath := func(path string, isDir bool) error {
			if err := p.FS.Chmod(path, chmodMode); err != nil {
				return err
			}

			// Verify special bits were applied (kernel may silently clear them)
			if p.FS.IsLocal() && chmodMode&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 {
				if after, err := p.FS.Stat(path); err == nil {
					applied := after.Mode & (os.ModeSetuid | os.ModeSetgid | os.ModeSticky)
					wanted := chmodMode & (os.ModeSetuid | os.ModeSetgid | os.ModeSticky)
					if applied != wanted {
						return fmt.Errorf("special bits could not be set (setuid/setgid/sticky) — may require sudo")
					}
				}
			}

			if ownerChanged && newUID >= 0 && newGID >= 0 {
				if err := p.FS.Chown(path, newUID, newGID); err != nil {
					return err
				}
			}

			if aclChanged && isDir {
				if err := dialog.SetDefaultACL(path, result.ACL); err != nil {
					return err
				}
			}
			return nil
		}

		// Apply to all entries
		var firstErr error
		for _, e := range entries {
			if e.Name == ".." {
				continue
			}
			ePath := p.FS.Join(p.Path, e.Name)

			if result.Recurse && e.IsDir {
				// Recursive: walk the directory tree
				firstErr = p.FS.Walk(ePath, func(path string, info vfs.FileInfo, err error) error {
					if err != nil {
						return err
					}
					return applyToPath(path, info.IsDir)
				})
			} else {
				firstErr = applyToPath(ePath, e.IsDir)
			}
			if firstErr != nil {
				break
			}
		}

		if firstErr != nil {
			dialog.ShowError(a.Pages, "Error: "+firstErr.Error(), func() {
				a.closeDialog("error")
			})
			a.ModalOpen = true
			a.TviewApp.SetFocus(a.Pages)
			return
		}

		p.Selection.Clear()
		p.Refresh()
		a.GetInactivePanel().Refresh()
	}, func() {
		a.closeDialog("chmod")
	})
	a.ModalOpen = true
	a.TviewApp.SetFocus(a.Pages)
}

// DeleteFiles handles F8.
func (a *App) DeleteFiles() {
	p := a.GetActivePanel()
	entries := p.GetSelectedOrCurrent()
	if len(entries) == 0 {
		return
	}

	desc := entryNames(entries)

	dialog.ShowConfirm(a.Pages, "Delete", "Delete "+desc+"?", func(yes bool) {
		a.closeDialog("confirm")
		if !yes {
			return
		}

		a.runWithSpinner(desc, func() error {
			for _, entry := range entries {
				path := p.FS.Join(p.Path, entry.Name)
				if err := fileops.Delete(p.FS, path); err != nil {
					return err
				}
			}
			return nil
		})
	})
	a.ModalOpen = true
	a.TviewApp.SetFocus(a.Pages)
}

// CalcDirSize calculates directory size with Space key.
func (a *App) CalcDirSize() {
	p := a.GetActivePanel()
	e := p.CurrentEntry()
	if e == nil || !e.IsDir || e.Name == ".." {
		return
	}

	dirPath := p.FS.Join(p.Path, e.Name)

	go func() {
		size := fileops.CalcDirSize(p.FS, dirPath)
		a.TviewApp.QueueUpdateDraw(func() {
			e.DirSize = size
			p.Render()
			p.UpdateTitle()
			p.MoveCursor(1)
		})
	}()
}

// InlineSearch appends a character to the panel's search buffer and jumps to matching entry.
func (a *App) InlineSearch(ch rune) {
	p := a.GetActivePanel()
	p.SearchBuf += string(ch)
	a.searchPrefixMatch(p)
	a.resetSearchTimer(p)
}

func (a *App) searchPrefixMatch(p *panel.Panel) {
	s := strings.ToLower(p.SearchBuf)
	for i, e := range p.Entries {
		if strings.HasPrefix(strings.ToLower(e.Name), s) {
			p.SetCursor(i)
			break
		}
	}
}

func (a *App) resetSearchTimer(p *panel.Panel) {
	if a.searchTimer != nil {
		a.searchTimer.Stop()
	}
	a.searchTimer = time.AfterFunc(1*time.Second, func() {
		a.TviewApp.QueueUpdate(func() {
			p.SearchBuf = ""
		})
	})
}

// ActivateMenu activates the top menu bar.
func (a *App) ActivateMenu() {
	a.MenuActive = true
	a.MenuBar.Active = true
	a.showMenuDropdown()
}

// DeactivateMenu hides the menu.
func (a *App) DeactivateMenu() {
	saved := a.activePanel
	a.MenuActive = false
	a.MenuBar.Active = false
	a.activeDropdown = nil
	a.Pages.RemovePage("dropdown")
	a.activePanel = saved
	a.focusActiveTable()
	a.updatePanelStates()
}

// showMenuDropdown builds a tview.List for the current menu and shows it.
func (a *App) showMenuDropdown() {
	panelDefs := func(p *panel.Panel) *menu.MenuDefs {
		return &menu.MenuDefs{
			OnBriefMode:    func() { p.Mode = panel.ModeBrief; a.SaveConfig(); a.DeactivateMenu() },
			OnFullMode:     func() { p.Mode = panel.ModeFull; a.SaveConfig(); a.DeactivateMenu() },
			OnSortName:     func() { a.setSortModeOn(p, panel.SortByName); a.DeactivateMenu() },
			OnSortExt:      func() { a.setSortModeOn(p, panel.SortByExtension); a.DeactivateMenu() },
			OnSortSize:     func() { a.setSortModeOn(p, panel.SortBySize); a.DeactivateMenu() },
			OnSortTime:     func() { a.setSortModeOn(p, panel.SortByTime); a.DeactivateMenu() },
			OnCopy:         func() { a.DeactivateMenu(); a.CopyFiles() },
			OnMove:         func() { a.DeactivateMenu(); a.MoveFiles() },
			OnMkDir:        func() { a.DeactivateMenu(); a.MakeDir() },
			OnDelete:       func() { a.DeactivateMenu(); a.DeleteFiles() },
			OnQuit:         func() { a.SaveConfig(); a.TviewApp.Stop() },
			OnSwapPanels:   func() { a.DeactivateMenu(); a.swapPanels() },
			OnRefresh:      func() { a.DeactivateMenu(); a.GetActivePanel().Refresh(); a.GetInactivePanel().Refresh() },
			OnViewFile:     func() { a.DeactivateMenu(); a.ViewFile() },
			OnEditFile:     func() { a.DeactivateMenu(); a.EditFile() },
			OnExportConfig: func() { a.DeactivateMenu(); a.ExportConfig() },
			OnImportConfig: func() { a.DeactivateMenu(); a.ImportConfig() },
			OnQuickPaths:   func() { a.DeactivateMenu(); a.ShowQuickPathsDialog() },
			OnCheckUpdate:  func() { a.DeactivateMenu(); a.CheckForUpdates() },
			OnSymlink:      func() { a.DeactivateMenu(); a.CreateSymlink() },
			OnRename:       func() { a.DeactivateMenu(); a.RenameFile() },
			OnChmod:        func() { a.DeactivateMenu(); a.ShowChmodDialog() },
			OnConnect:      func() { a.DeactivateMenu(); a.ShowServerDialogForPanel(p) },
			OnDisconnect:   func() { a.DeactivateMenu(); a.disconnectPanel(p) },
		}
	}

	var items []menu.MenuItem
	switch a.MenuBar.Selected {
	case 0:
		items = menu.LeftMenuItems(panelDefs(a.LeftPanel))
	case 1:
		items = menu.FileMenuItems(panelDefs(a.GetActivePanel()))
	case 2:
		items = menu.CommandsMenuItems(panelDefs(a.GetActivePanel()))
	case 3:
		defs := panelDefs(a.GetActivePanel())
		defs.CopyPreserveModeOn = a.CopyPreserveMode
		defs.OnTogglePreserve = func() {
			a.CopyPreserveMode = !a.CopyPreserveMode
			a.SaveConfig()
			a.DeactivateMenu()
		}
		items = menu.OptionsMenuItems(defs)
	case 4:
		items = menu.RightMenuItems(panelDefs(a.RightPanel))
	}

	if len(items) == 0 {
		return
	}

	dd := menu.NewDropdown()
	dd.SetItems(items)
	dd.Visible = true

	// Calculate position
	xPos := 0
	for i := 0; i < a.MenuBar.Selected; i++ {
		xPos += len(a.MenuBar.Items[i])
	}
	dd.X = xPos
	dd.Y = 1

	// Calculate size for tview rect
	maxWidth := 0
	for _, item := range items {
		w := len(item.Label) + len(item.Key) + 4
		if w > maxWidth {
			maxWidth = w
		}
	}
	width := maxWidth + 2
	height := len(items) + 2
	dd.SetRect(xPos, 1, width, height)

	dd.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		switch event.Key() {
		case tcell.KeyDown:
			dd.MoveDown()
			return nil
		case tcell.KeyUp:
			dd.MoveUp()
			return nil
		case tcell.KeyEnter:
			action := dd.CurrentAction()
			if action != nil {
				action()
			}
			return nil
		case tcell.KeyLeft:
			a.MenuBar.MoveLeft()
			a.showMenuDropdown()
			return nil
		case tcell.KeyRight:
			a.MenuBar.MoveRight()
			a.showMenuDropdown()
			return nil
		case tcell.KeyEscape, tcell.KeyF9:
			a.DeactivateMenu()
			return nil
		case tcell.KeyF10:
			a.SaveConfig()
			a.TviewApp.Stop()
			return nil
		case tcell.KeyRune:
			r := unicode.ToUpper(event.Rune())
			// MenuBar hotkeys take priority (L/F/C/R navigate between menus)
			if idx := a.MenuBar.FindItemByHotKey(r); idx >= 0 {
				a.MenuBar.Selected = idx
				a.showMenuDropdown()
				return nil
			}
			// Dropdown item hotkeys
			if idx := dd.FindItemByHotKey(r); idx >= 0 {
				dd.Selected = idx
				if action := dd.Items[idx].Action; action != nil {
					action()
				}
				return nil
			}
		}
		return event
	})

	a.Pages.RemovePage("dropdown")
	a.activeDropdown = dd
	a.Pages.AddPage("dropdown", dd, false, true)
	a.TviewApp.SetFocus(dd)
}

func (a *App) setSortMode(mode panel.SortMode) {
	a.setSortModeOn(a.GetActivePanel(), mode)
}

func (a *App) setSortModeOn(p *panel.Panel, mode panel.SortMode) {
	p.SortMode = mode
	panel.SortEntries(p.Entries, mode)
	p.SetCursor(0)
	p.Render()
	a.SaveConfig()
}

// SaveConfig persists panel display modes, sort modes, and paths.
// It preserves existing servers from the config file.
func (a *App) SaveConfig() {
	cfg := config.Load()
	a.saveConfigWithServers(cfg)
}

// ExportConfig exports the full config (panels + servers) to a user-specified file.
func (a *App) ExportConfig() {
	p := a.GetActivePanel()
	defaultPath := filepath.Join(p.Path, "vc-config.json")
	dialog.ShowInput(a.Pages, "Export config", "Export config to:", defaultPath, func(target string) {
		a.closeDialog("input")
		if target == "" {
			return
		}

		cfg := config.Load()
		data, err := json.MarshalIndent(cfg, "", "  ")
		if err != nil {
			dialog.ShowError(a.Pages, "Export error: "+err.Error(), func() {
				a.closeDialog("error")
			})
			a.ModalOpen = true
			a.TviewApp.SetFocus(a.Pages)
			return
		}

		if err := os.WriteFile(target, data, 0600); err != nil {
			dialog.ShowError(a.Pages, "Export error: "+err.Error(), func() {
				a.closeDialog("error")
			})
			a.ModalOpen = true
			a.TviewApp.SetFocus(a.Pages)
			return
		}

		a.GetActivePanel().Refresh()
		a.GetInactivePanel().Refresh()
	}, func() {
		a.closeDialog("input")
	})
	a.ModalOpen = true
	a.TviewApp.SetFocus(a.Pages)
}

// ImportConfig imports config from a user-specified file, merging servers.
func (a *App) ImportConfig() {
	dialog.ShowInput(a.Pages, "Import config", "Import config from:", "vc-config.json", func(target string) {
		a.closeDialog("input")
		if target == "" {
			return
		}

		data, err := os.ReadFile(target)
		if err != nil {
			dialog.ShowError(a.Pages, "Import error: "+err.Error(), func() {
				a.closeDialog("error")
			})
			a.ModalOpen = true
			a.TviewApp.SetFocus(a.Pages)
			return
		}

		var imported config.Config
		if err := json.Unmarshal(data, &imported); err != nil {
			dialog.ShowError(a.Pages, "Import error: "+err.Error(), func() {
				a.closeDialog("error")
			})
			a.ModalOpen = true
			a.TviewApp.SetFocus(a.Pages)
			return
		}

		// Apply panel settings
		a.LeftPanel.Mode = panel.DisplayMode(imported.LeftPanel.Mode)
		a.LeftPanel.SortMode = panel.SortMode(imported.LeftPanel.SortMode)
		if imported.LeftPanel.Path != "" {
			a.LeftPanel.NavigateTo(imported.LeftPanel.Path, "")
		}
		a.RightPanel.Mode = panel.DisplayMode(imported.RightPanel.Mode)
		a.RightPanel.SortMode = panel.SortMode(imported.RightPanel.SortMode)
		if imported.RightPanel.Path != "" {
			a.RightPanel.NavigateTo(imported.RightPanel.Path, "")
		}

		// Merge servers: imported list keeps its order, existing-only servers are appended
		current := config.Load()
		importedNames := make(map[string]struct{})
		for _, s := range imported.Servers {
			importedNames[s.Name] = struct{}{}
		}
		merged := make([]config.ServerConfig, 0, len(imported.Servers)+len(current.Servers))
		merged = append(merged, imported.Servers...)
		for _, s := range current.Servers {
			if _, exists := importedNames[s.Name]; !exists {
				merged = append(merged, s)
			}
		}

		a.saveConfigWithServers(&config.Config{Servers: merged})
		a.LeftPanel.Refresh()
		a.RightPanel.Refresh()

	}, func() {
		a.closeDialog("input")
	})
	a.ModalOpen = true
	a.TviewApp.SetFocus(a.Pages)
}

func (a *App) swapPanels() {
	a.LeftPanel.Path, a.RightPanel.Path = a.RightPanel.Path, a.LeftPanel.Path
	a.LeftPanel.FS, a.RightPanel.FS = a.RightPanel.FS, a.LeftPanel.FS
	a.LeftPanel.ConnectedServer, a.RightPanel.ConnectedServer = a.RightPanel.ConnectedServer, a.LeftPanel.ConnectedServer
	a.LeftPanel.Refresh()
	a.RightPanel.Refresh()
}

// ShowHelpDialog displays the F1 help dialog with keyboard shortcuts.
func (a *App) ShowHelpDialog() {
	dialog.ShowHelp(a.Pages, func() {
		a.closeDialog("help_dialog")
	})
	a.ModalOpen = true
	a.TviewApp.SetFocus(a.Pages)
}

// ShowServerDialogForPanel opens the server connection dialog targeting a specific panel.
func (a *App) ShowServerDialogForPanel(targetPanel *panel.Panel) {
	cfg := config.Load()

	var showDialog func()
	showDialog = func() {
		dialog.ShowServerDialog(a.Pages, cfg.Servers, dialog.ServerDialogCallbacks{
			OnConnect: func(srv config.ServerConfig) {
				a.closeDialog("server_dialog")
				a.connectPanel(targetPanel, srv)
			},
			OnDisconnect: func(name string) {
				a.closeDialog("server_dialog")
				if targetPanel.ConnectedServer == name {
					a.disconnectPanel(targetPanel)
				}
			},
			OnAdd: func() {
				a.Pages.RemovePage("server_dialog")
				dialog.ShowServerEdit(a.Pages, "Add Server", config.ServerConfig{Protocol: "sftp"}, func(srv config.ServerConfig) {
					a.Pages.RemovePage("server_edit")
					cfg.Servers = append(cfg.Servers, srv)
					a.saveConfigWithServers(cfg)
					showDialog()
				}, func() {
					a.Pages.RemovePage("server_edit")
					a.ModalOpen = false
					showDialog()
				})
			},
			OnAddSeparator: func(idx int, label string) {
				a.Pages.RemovePage("server_dialog")
				dialog.ShowInput(a.Pages, "Separator", "Label:", "", func(label string) {
					a.closeDialog("input")
					sep := config.ServerConfig{Name: label, Protocol: "separator"}
					cfg.Servers = append(cfg.Servers[:idx], append([]config.ServerConfig{sep}, cfg.Servers[idx:]...)...)
					a.saveConfigWithServers(cfg)
					showDialog()
				}, func() {
					a.closeDialog("input")
					showDialog()
				})
				a.ModalOpen = true
				a.TviewApp.SetFocus(a.Pages)
			},
			OnEdit: func(idx int, srv config.ServerConfig) {
				a.Pages.RemovePage("server_dialog")
				dialog.ShowServerEdit(a.Pages, "Edit Server", srv, func(updated config.ServerConfig) {
					a.Pages.RemovePage("server_edit")
					cfg.Servers[idx] = updated
					a.saveConfigWithServers(cfg)
					showDialog()
				}, func() {
					a.Pages.RemovePage("server_edit")
					a.ModalOpen = false
					showDialog()
				})
			},
			OnDelete: func(idx int) {
				a.closeDialog("server_dialog")
				name := cfg.Servers[idx].Name
				confirmMsg := "Delete server '" + name + "'?"
				if cfg.Servers[idx].IsSeparator() {
					label := name
					if label == "" {
						label = "(empty)"
					}
					confirmMsg = "Delete separator '" + label + "'?"
				}
				dialog.ShowConfirm(a.Pages, "Delete", confirmMsg, func(yes bool) {
					a.closeDialog("confirm")
					if yes {
						cfg.Servers = append(cfg.Servers[:idx], cfg.Servers[idx+1:]...)
						a.saveConfigWithServers(cfg)
					}
					showDialog()
				})
				a.ModalOpen = true
				a.TviewApp.SetFocus(a.Pages)
			},
			OnMove: func(fromIdx, toIdx int) {
				a.saveConfigWithServers(cfg)
			},
			OnClose: func() {
				a.closeDialog("server_dialog")
			},
			IsConnected: func(name string) bool {
				return a.ConnMgr.IsConnected(name)
			},
		})
		a.ModalOpen = true
		a.TviewApp.SetFocus(a.Pages)
	}
	showDialog()
}

// ShowServerDialog opens the server connection dialog for the active panel.
func (a *App) ShowServerDialog() {
	cfg := config.Load()

	var showDialog func()
	showDialog = func() {
		dialog.ShowServerDialog(a.Pages, cfg.Servers, dialog.ServerDialogCallbacks{
			OnConnect: func(srv config.ServerConfig) {
				a.closeDialog("server_dialog")
				a.connectPanel(a.GetActivePanel(), srv)
			},
			OnDisconnect: func(name string) {
				a.closeDialog("server_dialog")
				p := a.GetActivePanel()
				if p.ConnectedServer == name {
					a.disconnectPanel(p)
				}
			},
			OnAdd: func() {
				a.Pages.RemovePage("server_dialog")
				dialog.ShowServerEdit(a.Pages, "Add Server", config.ServerConfig{Protocol: "sftp"}, func(srv config.ServerConfig) {
					a.Pages.RemovePage("server_edit")
					cfg.Servers = append(cfg.Servers, srv)
					a.saveConfigWithServers(cfg)
					showDialog()
				}, func() {
					a.Pages.RemovePage("server_edit")
					a.ModalOpen = false
					showDialog()
				})
			},
			OnAddSeparator: func(idx int, label string) {
				a.Pages.RemovePage("server_dialog")
				dialog.ShowInput(a.Pages, "Separator", "Label:", "", func(label string) {
					a.closeDialog("input")
					sep := config.ServerConfig{Name: label, Protocol: "separator"}
					cfg.Servers = append(cfg.Servers[:idx], append([]config.ServerConfig{sep}, cfg.Servers[idx:]...)...)
					a.saveConfigWithServers(cfg)
					showDialog()
				}, func() {
					a.closeDialog("input")
					showDialog()
				})
				a.ModalOpen = true
				a.TviewApp.SetFocus(a.Pages)
			},
			OnEdit: func(idx int, srv config.ServerConfig) {
				a.Pages.RemovePage("server_dialog")
				dialog.ShowServerEdit(a.Pages, "Edit Server", srv, func(updated config.ServerConfig) {
					a.Pages.RemovePage("server_edit")
					cfg.Servers[idx] = updated
					a.saveConfigWithServers(cfg)
					showDialog()
				}, func() {
					a.Pages.RemovePage("server_edit")
					a.ModalOpen = false
					showDialog()
				})
			},
			OnDelete: func(idx int) {
				a.closeDialog("server_dialog")
				name := cfg.Servers[idx].Name
				confirmMsg := "Delete server '" + name + "'?"
				if cfg.Servers[idx].IsSeparator() {
					label := name
					if label == "" {
						label = "(empty)"
					}
					confirmMsg = "Delete separator '" + label + "'?"
				}
				dialog.ShowConfirm(a.Pages, "Delete", confirmMsg, func(yes bool) {
					a.closeDialog("confirm")
					if yes {
						cfg.Servers = append(cfg.Servers[:idx], cfg.Servers[idx+1:]...)
						a.saveConfigWithServers(cfg)
					}
					showDialog()
				})
				a.ModalOpen = true
				a.TviewApp.SetFocus(a.Pages)
			},
			OnMove: func(fromIdx, toIdx int) {
				a.saveConfigWithServers(cfg)
			},
			OnClose: func() {
				a.closeDialog("server_dialog")
			},
			IsConnected: func(name string) bool {
				return a.ConnMgr.IsConnected(name)
			},
		})
		a.ModalOpen = true
		a.TviewApp.SetFocus(a.Pages)
	}
	showDialog()
}

// keyLabels returns what the key picker shows for each key: the file name,
// or the key as given when two of them share a file name.
func keyLabels(keys []string) []string {
	labels := make([]string, len(keys))
	seen := map[string]int{}
	for i, k := range keys {
		labels[i] = filepath.Base(vfs.ExpandKeyPath(k))
		seen[labels[i]]++
	}
	for i, k := range keys {
		if seen[labels[i]] > 1 {
			labels[i] = k
		}
	}
	return labels
}

// connectPanel connects the panel to the server. When the server lists
// several keys (e.g. one per security key), it first asks which one to use;
// the key of the last successful connection is preselected.
func (a *App) connectPanel(p *panel.Panel, srv config.ServerConfig) {
	keys := vfs.SplitKeyPaths(srv.KeyPath)
	if srv.Protocol != "sftp" || len(keys) < 2 || a.ConnMgr.IsConnected(srv.Name) {
		a.connectPanelWithKey(p, srv)
		return
	}
	dialog.ShowKeyDialog(a.Pages, keyLabels(keys), vfs.KeyIndex(keys, config.Load().LastKey), func(idx int) {
		a.closeDialog("keypick")
		srv.KeyPath = keys[idx]
		a.connectPanelWithKey(p, srv)
	}, func() {
		a.closeDialog("keypick")
	})
	a.ModalOpen = true
	a.TviewApp.SetFocus(a.Pages)
}

func (a *App) connectPanelWithKey(p *panel.Panel, srv config.ServerConfig) {
	// System ssh may prompt for a PIN, passphrase or security key touch on the
	// terminal, so the TUI is suspended while it connects.
	if vfs.UsesSystemSSH(srv) && !a.ConnMgr.IsConnected(srv.Name) {
		var fs vfs.FileSystem
		var err error
		a.TviewApp.Suspend(func() {
			if srv.Via != "" {
				fmt.Printf("\r\nConnecting to %s via ssh through %s... (Ctrl+C to cancel)\r\n", srv.Name, srv.Via)
			} else {
				fmt.Printf("\r\nConnecting to %s via ssh... (Ctrl+C to cancel)\r\n", srv.Name)
			}
			// Ctrl+C must only stop ssh, not vc
			sig := make(chan os.Signal, 1)
			signal.Notify(sig, os.Interrupt)
			defer signal.Stop(sig)
			fs, err = a.ConnMgr.Connect(srv)
		})
		a.finishConnect(p, srv, fs, err)
		return
	}

	// Show a simple "connecting" message
	dialog.ShowError(a.Pages, "Connecting to "+srv.Name+"...", nil)
	a.ModalOpen = true
	a.TviewApp.SetFocus(a.Pages)
	a.TviewApp.ForceDraw()

	go func() {
		fs, err := a.ConnMgr.Connect(srv)
		a.TviewApp.QueueUpdateDraw(func() {
			a.closeDialog("error")
			a.finishConnect(p, srv, fs, err)
		})
	}()
}

func (a *App) finishConnect(p *panel.Panel, srv config.ServerConfig, fs vfs.FileSystem, err error) {
	if err != nil {
		dialog.ShowError(a.Pages, "Connection failed: "+err.Error(), func() {
			a.closeDialog("error")
		})
		a.ModalOpen = true
		a.TviewApp.SetFocus(a.Pages)
		return
	}

	p.FS = fs
	p.ConnectedServer = srv.Name
	p.Path = "/"
	p.Refresh()

	// Remember the key that worked: it is the default of the next key picker.
	if keys := vfs.SplitKeyPaths(srv.KeyPath); srv.Protocol == "sftp" && len(keys) == 1 {
		if cfg := config.Load(); cfg.LastKey != keys[0] {
			cfg.LastKey = keys[0]
			a.saveConfigWithServers(cfg)
		}
	}
}

func (a *App) disconnectPanel(p *panel.Panel) {
	name := p.ConnectedServer
	if name == "" {
		return
	}

	// Check if the other panel uses the same connection
	other := a.GetInactivePanel()
	otherUsesSame := other.ConnectedServer == name

	p.FS = vfs.NewLocalFS()
	p.ConnectedServer = ""
	home, err := os.UserHomeDir()
	if err != nil {
		home = "/"
	}
	p.Path = home
	p.Refresh()

	if !otherUsesSame {
		a.ConnMgr.Disconnect(name)
	}
}

func (a *App) saveConfigWithServers(cfg *config.Config) {
	leftPath := ""
	if a.LeftPanel.FS.IsLocal() {
		leftPath = a.LeftPanel.Path
	}
	rightPath := ""
	if a.RightPanel.FS.IsLocal() {
		rightPath = a.RightPanel.Path
	}
	cfg.LeftPanel = config.PanelConfig{Mode: int(a.LeftPanel.Mode), SortMode: int(a.LeftPanel.SortMode), Path: leftPath}
	cfg.RightPanel = config.PanelConfig{Mode: int(a.RightPanel.Mode), SortMode: int(a.RightPanel.SortMode), Path: rightPath}
	cfg.ActivePanel = a.activePanel
	cfg.CopyPreserveMode = a.CopyPreserveMode
	config.Save(cfg)
}

// ShowDriveSelector shows a drive selection dialog (Windows only).
func (a *App) ShowDriveSelector() {
	drives := platform.GetDrives()
	if len(drives) == 0 {
		return
	}

	p := a.GetActivePanel()
	dialog.ShowDriveDialog(a.Pages, drives, func(drive string) {
		a.closeDialog("drive_dialog")
		p.NavigateTo(drive, "")
	}, func() {
		a.closeDialog("drive_dialog")
	})
	a.ModalOpen = true
	a.TviewApp.SetFocus(a.Pages)
}

// ShowQuickPathsDialog opens the quick paths (1-9) dialog.
func (a *App) ShowQuickPathsDialog() {
	cfg := config.Load()
	if cfg.QuickPaths == nil {
		cfg.QuickPaths = make(map[string]string)
	}

	var showDialog func()
	showDialog = func() {
		dialog.ShowQuickPathsDialog(a.Pages, cfg.QuickPaths, dialog.QuickPathsCallbacks{
			OnSet: func(slot int) {
				key := fmt.Sprintf("%d", slot)
				cfg.QuickPaths[key] = a.GetActivePanel().Path
				a.saveConfigWithServers(cfg)
				a.Pages.RemovePage("quickpaths")
				a.ModalOpen = false
				showDialog()
			},
			OnEdit: func(slot int, current string) {
				a.Pages.RemovePage("quickpaths")
				key := fmt.Sprintf("%d", slot)
				dialog.ShowInput(a.Pages, fmt.Sprintf("Quick Path %d", slot), "Path:", current, func(path string) {
					a.closeDialog("input")
					if path != "" {
						cfg.QuickPaths[key] = path
					} else {
						delete(cfg.QuickPaths, key)
					}
					a.saveConfigWithServers(cfg)
					showDialog()
				}, func() {
					a.closeDialog("input")
					showDialog()
				})
				a.ModalOpen = true
				a.TviewApp.SetFocus(a.Pages)
			},
			OnDelete: func(slot int) {
				key := fmt.Sprintf("%d", slot)
				delete(cfg.QuickPaths, key)
				a.saveConfigWithServers(cfg)
				a.Pages.RemovePage("quickpaths")
				a.ModalOpen = false
				showDialog()
			},
			OnGo: func(slot int) {
				a.closeDialog("quickpaths")
				a.navigateToQuickPath(slot, cfg.QuickPaths)
			},
			OnClose: func() {
				a.closeDialog("quickpaths")
			},
		})
		a.ModalOpen = true
		a.TviewApp.SetFocus(a.Pages)
	}
	showDialog()
}

// navigateToQuickPath navigates the active panel to the path stored in the given slot.
func (a *App) navigateToQuickPath(slot int, paths map[string]string) {
	key := fmt.Sprintf("%d", slot)
	path, ok := paths[key]
	if !ok || path == "" {
		return
	}
	p := a.GetActivePanel()
	p.NavigateTo(path, "")
}

func (a *App) showRemoteError(operation string) {
	dialog.ShowError(a.Pages, operation+" is not available on remote panels.", func() {
		a.closeDialog("error")
	})
	a.ModalOpen = true
	a.TviewApp.SetFocus(a.Pages)
}

// lookupUID resolves a username to uid. Returns -1 if not found.
func lookupUID(name string) int {
	u, err := user.Lookup(name)
	if err != nil {
		return -1
	}
	uid, err := strconv.Atoi(u.Uid)
	if err != nil {
		return -1
	}
	return uid
}

// lookupGID resolves a group name to gid. Returns -1 if not found.
func lookupGID(name string) int {
	g, err := user.LookupGroup(name)
	if err != nil {
		return -1
	}
	gid, err := strconv.Atoi(g.Gid)
	if err != nil {
		return -1
	}
	return gid
}

func entryNames(entries []model.FileEntry) string {
	if len(entries) == 1 {
		return entries[0].Name
	}
	return fmt.Sprintf("%d files/dirs", len(entries))
}

// runWithSpinner runs fn in a goroutine with a non-modal spinner, then refreshes panels.
func (a *App) runWithSpinner(displayName string, fn func() error) {
	p := a.GetActivePanel()
	stopSpinner := a.startSpinner(displayName)

	go func() {
		err := fn()

		a.TviewApp.QueueUpdateDraw(func() {
			saved := a.activePanel
			stopSpinner()
			a.activePanel = saved
			a.focusActiveTable()
			a.updatePanelStates()
			if err != nil {
				dialog.ShowError(a.Pages, "Error: "+err.Error(), func() {
					a.closeDialog("error")
				})
				a.ModalOpen = true
				a.TviewApp.SetFocus(a.Pages)
				return
			}
			p.Selection.Clear()
			p.Refresh()
			a.GetInactivePanel().Refresh()
		})
	}()
}

// runWithSpinnerOverwrite is like runWithSpinner but checks for existing destination
// files and shows an overwrite confirmation dialog before each operation.
func (a *App) runWithSpinnerOverwrite(displayName string, dstFS vfs.FileSystem, entries []model.FileEntry, dstPathFn func(entry model.FileEntry) string, fn func(entry model.FileEntry) error) {
	p := a.GetActivePanel()
	stopSpinner := a.startSpinner(displayName)

	go func() {
		var firstErr error
		overwriteAll := false

		for _, entry := range entries {
			if !overwriteAll {
				dstPath := dstPathFn(entry)
				if _, err := dstFS.Stat(dstPath); err == nil {
					// Destination exists — ask user
					ch := make(chan dialog.OverwriteChoice, 1)
					a.TviewApp.QueueUpdateDraw(func() {
						a.ModalOpen = true
						dialog.ShowOverwrite(a.Pages, entry.Name, func(choice dialog.OverwriteChoice) {
							a.Pages.RemovePage("overwrite")
							a.ModalOpen = false
							ch <- choice
						})
						a.TviewApp.SetFocus(a.Pages)
					})
					choice := <-ch
					switch choice {
					case dialog.OverwriteNo:
						continue
					case dialog.OverwriteAll:
						overwriteAll = true
					case dialog.OverwriteCancel:
						goto finish
					}
					// OverwriteYes → proceed
				}
			}

			if err := fn(entry); err != nil {
				firstErr = err
				break
			}
		}

	finish:
		a.TviewApp.QueueUpdateDraw(func() {
			saved := a.activePanel
			stopSpinner()
			a.activePanel = saved
			a.focusActiveTable()
			a.updatePanelStates()
			if firstErr != nil {
				dialog.ShowError(a.Pages, "Error: "+firstErr.Error(), func() {
					a.closeDialog("error")
				})
				a.ModalOpen = true
				a.TviewApp.SetFocus(a.Pages)
				return
			}
			p.Selection.Clear()
			p.Refresh()
			a.GetInactivePanel().Refresh()
		})
	}()
}

// encryptFile encrypts srcPath with AES-256-GCM and writes to dstPath.
// File format: [2 byte filename length][filename][16 byte salt][12 byte nonce][ciphertext+tag]
func encryptFile(fsys vfs.FileSystem, srcPath, dstPath, password string) error {
	plaintext, err := fsys.ReadFile(srcPath)
	if err != nil {
		return err
	}

	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return err
	}

	key := argon2.IDKey([]byte(password), salt, 1, 64*1024, 4, 32)

	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}

	nonce := make([]byte, gcm.NonceSize()) // 12 bytes
	if _, err := rand.Read(nonce); err != nil {
		return err
	}

	origName := fsys.Base(srcPath)
	if len(origName) > 65535 {
		return fmt.Errorf("file name too long")
	}

	// Build header: filename length (uint16 big-endian) + filename
	var header []byte
	header = binary.BigEndian.AppendUint16(header, uint16(len(origName)))
	header = append(header, []byte(origName)...)

	// Header is included as AAD so any tampering with the filename is detected
	ciphertext := gcm.Seal(nil, nonce, plaintext, header)

	out, err := fsys.Create(dstPath, 0600)
	if err != nil {
		return err
	}

	// header + salt + nonce + ciphertext
	for _, part := range [][]byte{header, salt, nonce, ciphertext} {
		if _, err := out.Write(part); err != nil {
			out.Close()
			fsys.Remove(dstPath) // no half-written output
			return err
		}
	}
	if err := out.Close(); err != nil {
		fsys.Remove(dstPath)
		return err
	}
	return nil
}

// decryptFile decrypts srcPath and writes the original file to dstDir with its original name.
// Returns the original filename.
func decryptFile(fsys vfs.FileSystem, srcPath, dstDir, password string) (string, error) {
	data, err := fsys.ReadFile(srcPath)
	if err != nil {
		return "", err
	}

	if len(data) < 2 {
		return "", fmt.Errorf("invalid encrypted file")
	}

	nameLen := binary.BigEndian.Uint16(data[:2])
	offset := 2 + int(nameLen)

	if len(data) < offset+16+12 {
		return "", fmt.Errorf("invalid encrypted file")
	}

	origName := string(data[2:offset])
	salt := data[offset : offset+16]
	nonce := data[offset+16 : offset+16+12]
	ciphertext := data[offset+16+12:]

	key := argon2.IDKey([]byte(password), salt, 1, 64*1024, 4, 32)

	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}

	header := data[:offset] // filename length + filename
	plaintext, err := gcm.Open(nil, nonce, ciphertext, header)
	if err != nil {
		return "", fmt.Errorf("decryption failed (wrong password?)")
	}

	// The stored name is authenticated, but a crafted file could still carry a
	// path — never let it escape dstDir, and never overwrite an existing file.
	origName = path.Base(strings.ReplaceAll(origName, "\\", "/"))
	if origName == "" || origName == "." || origName == "/" {
		origName = "decrypted"
	}
	origName = uniqueFileName(fsys, dstDir, origName)

	dstPath := fsys.Join(dstDir, origName)
	out, err := fsys.Create(dstPath, 0600)
	if err != nil {
		return "", err
	}
	if _, err := out.Write(plaintext); err != nil {
		out.Close()
		fsys.Remove(dstPath)
		return "", err
	}
	if err := out.Close(); err != nil {
		fsys.Remove(dstPath)
		return "", err
	}

	return origName, nil
}

// uniqueFileName returns name, or name with a numeric suffix before the
// extension, so that it does not exist in dir yet.
func uniqueFileName(fsys vfs.FileSystem, dir, name string) string {
	if _, err := fsys.Stat(fsys.Join(dir, name)); err != nil {
		return name
	}
	ext := path.Ext(name)
	base := strings.TrimSuffix(name, ext)
	for i := 2; ; i++ {
		candidate := fmt.Sprintf("%s%d%s", base, i, ext)
		if _, err := fsys.Stat(fsys.Join(dir, candidate)); err != nil {
			return candidate
		}
	}
}

// uniqueExtractDir returns a unique directory path for extracting an archive.
// It strips the archive extension and appends a number suffix if needed.
func uniqueExtractDir(parentDir, archiveName string) string {
	lower := strings.ToLower(archiveName)
	base := archiveName
	switch {
	case strings.HasSuffix(lower, ".tar.gz"):
		base = archiveName[:len(archiveName)-7]
	case strings.HasSuffix(lower, ".tgz"):
		base = archiveName[:len(archiveName)-4]
	case strings.HasSuffix(lower, ".zip"):
		base = archiveName[:len(archiveName)-4]
	case strings.HasSuffix(lower, ".tar"):
		base = archiveName[:len(archiveName)-4]
	}

	candidate := filepath.Join(parentDir, base)
	if _, err := os.Stat(candidate); os.IsNotExist(err) {
		return candidate
	}
	for i := 2; ; i++ {
		candidate = filepath.Join(parentDir, fmt.Sprintf("%s%d", base, i))
		if _, err := os.Stat(candidate); os.IsNotExist(err) {
			return candidate
		}
	}
}

// extractZip extracts a zip archive to destDir.
func extractZip(zipPath, destDir string) error {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer r.Close()

	for _, f := range r.File {
		target := filepath.Join(destDir, f.Name)
		if filepath.Clean(target) == filepath.Clean(destDir) {
			continue // "." / "./" entry: the destination itself
		}
		// ZipSlip protection
		if !strings.HasPrefix(filepath.Clean(target), filepath.Clean(destDir)+string(os.PathSeparator)) {
			return fmt.Errorf("invalid path in archive: %s", f.Name)
		}

		if f.FileInfo().IsDir() {
			os.MkdirAll(target, 0755)
			continue
		}

		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}

		rc, err := f.Open()
		if err != nil {
			return err
		}

		out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, extractMode(f.Mode()))
		if err != nil {
			rc.Close()
			return err
		}

		_, err = io.Copy(out, rc)
		rc.Close()
		out.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// extractTar extracts a tar (or tar.gz/tgz) archive to destDir.
// Gzip detection is based on the file's magic bytes.
func extractTar(tarPath, destDir string) error {
	f, err := os.Open(tarPath)
	if err != nil {
		return err
	}
	defer f.Close()

	// Detect gzip by reading magic bytes
	magic := make([]byte, 2)
	if _, err := io.ReadFull(f, magic); err != nil {
		return err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}

	var tr *tar.Reader
	if magic[0] == 0x1f && magic[1] == 0x8b {
		gr, err := gzip.NewReader(f)
		if err != nil {
			return err
		}
		defer gr.Close()
		tr = tar.NewReader(gr)
	} else {
		tr = tar.NewReader(f)
	}

	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}

		target := filepath.Join(destDir, header.Name)
		if filepath.Clean(target) == filepath.Clean(destDir) {
			continue // "./" entry written by GNU tar for the root directory
		}
		// ZipSlip protection
		if !strings.HasPrefix(filepath.Clean(target), filepath.Clean(destDir)+string(os.PathSeparator)) {
			return fmt.Errorf("invalid path in archive: %s", header.Name)
		}

		switch header.Typeflag {
		case tar.TypeDir:
			os.MkdirAll(target, 0755)
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
				return err
			}
			out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, extractMode(os.FileMode(header.Mode)))
			if err != nil {
				return err
			}
			_, err = io.Copy(out, tr)
			out.Close()
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// extractMode returns the permission bits for an extracted file; archives made
// on Windows often carry no permissions at all, which would leave the file
// unreadable.
func extractMode(m os.FileMode) os.FileMode {
	if m.Perm() == 0 {
		return 0644
	}
	return m.Perm()
}
