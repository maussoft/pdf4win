//go:build windows

package ui

// Finding a text in all documents of a folder, and the list of signatures
// of a document. The search runs in goroutines (package search); what it
// finds comes into a list while it runs, and a row of the list opens the
// file at the page with the text marked.

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"

	"github.com/mevdschee/pdf4win/internal/search"
	"github.com/rodrigocfd/windigo/co"
	"github.com/rodrigocfd/windigo/ui"
	"github.com/rodrigocfd/windigo/win"
	"github.com/rodrigocfd/windigo/x/cosh"
	"github.com/rodrigocfd/windigo/x/winsh"
)

// searchExts are the kinds of files that a search in a folder reads.
var searchExts = []string{".pdf", ".epub", ".mobi", ".azw", ".azw3", ".fb2", ".fb2.zip", ".chm", ".docx", ".pptx", ".xlsx", ".html", ".htm", ".md", ".txt"}

// pickFolder asks for a folder.
func pickFolder(owner win.HWND, current string) (string, bool) {
	rel := win.NewOleReleaser()
	defer rel.Release()
	var dlg *winsh.IFileOpenDialog
	if err := win.CoCreateInstance(rel, &cosh.CLSID_FileOpenDialog, nil, co.CLSCTX_INPROC_SERVER, &dlg); err != nil {
		return "", false
	}
	opts, _ := dlg.GetOptions()
	dlg.SetOptions(opts | cosh.FOS_FORCEFILESYSTEM | cosh.FOS_PICKFOLDERS)
	startIn(rel, &dlg.IFileDialog, current)
	if ok, _ := dlg.Show(owner); !ok {
		return "", false
	}
	item, err := dlg.GetResult(rel)
	if err != nil {
		return "", false
	}
	path, err := item.GetDisplayName(cosh.SIGDN_FILESYSPATH)
	return path, err == nil && path != ""
}

// folderHit is a row of the list that can be opened.
type folderHit struct {
	path string
	page int
}

func (a *App) findInFolder() {
	current := ""
	if d := a.doc(); d != nil && d.path != "" {
		current = d.path
	} else if len(a.cfg.Recent) > 0 {
		current = a.cfg.Recent[0].Path
	}
	dir, ok := pickFolder(a.wnd.Hwnd(), current)
	if !ok {
		return
	}
	initial := ""
	if d := a.doc(); d != nil {
		initial = d.find.needle
	}
	needle, ok := a.prompt("Find in a folder", "Find in "+shortPath(dir)+":", initial, false)
	if needle = strings.TrimSpace(needle); !ok || needle == "" {
		return
	}
	a.folderResults(dir, needle)
}

// folderResults searches and shows what is found.
func (a *App) folderResults(dir, needle string) {
	const w, h = 720, 520
	f := newForm(a, "Find in a folder", w, h)
	status := f.label("Looking for files...", 16, 10, w-32)
	tree := ui.NewTreeView(f.wnd, ui.OptsTreeView().
		Position(ui.Dpi(16, 40)).
		Size(ui.Dpi(w-32, h-100)).
		CtrlStyle(co.TVS_HASBUTTONS|co.TVS_LINESATROOT|co.TVS_SHOWSELALWAYS|co.TVS_FULLROWSELECT|co.TVS_NOHSCROLL).
		WndStyle(co.WS_CHILD|co.WS_VISIBLE|co.WS_TABSTOP|co.WS_BORDER).
		WndExStyle(co.WS_EX_LEFT))
	var (
		stop   atomic.Bool
		closed bool
		chosen *folderHit
	)
	choose := func() bool {
		item, ok := tree.SelectedItem()
		if !ok {
			return false
		}
		if hit, ok := item.Data().(folderHit); ok {
			chosen = &hit
			return true
		}
		// The row of a file: its first place.
		if kids := item.Children(); len(kids) > 0 {
			if hit, ok := kids[0].Data().(folderHit); ok {
				chosen = &hit
				return true
			}
		}
		return false
	}
	ui.NewButton(f.wnd, ui.OptsButton().Text("&Open").Position(ui.Dpi(w-200, h-46)).Width(ui.DpiX(84)).
		CtrlStyle(co.BS_DEFPUSHBUTTON|co.BS_PUSHBUTTON).CtrlId(uint16(co.ID_OK)))
	ui.NewButton(f.wnd, ui.OptsButton().Text("Close").Position(ui.Dpi(w-108, h-46)).Width(ui.DpiX(84)).CtrlId(uint16(co.ID_CANCEL)))
	f.wnd.On().WmCommandAccelMenu(uint16(co.ID_OK), func() {
		if choose() {
			closeModal(f.wnd)
		}
	})
	f.wnd.On().WmCommandAccelMenu(uint16(co.ID_CANCEL), func() { closeModal(f.wnd) })
	tree.On().NmDblClk(func() int {
		if item, ok := tree.SelectedItem(); ok {
			if _, isHit := item.Data().(folderHit); isHit && choose() {
				closeModal(f.wnd)
			}
		}
		return 0
	})
	f.first = tree.Hwnd
	f.created = append(f.created, func() {
		themeTree(tree.Hwnd(), colors.field)
		opts := search.Options{MatchCase: a.cfg.MatchCase, WholeWord: a.cfg.WholeWord, Exts: searchExts}
		go func() {
			res := search.Folder(dir, needle, opts, &stop,
				func(path string, hits []search.Hit) {
					a.post(func() {
						if closed {
							return
						}
						rel, err := filepath.Rel(dir, path)
						if err != nil {
							rel = filepath.Base(path)
						}
						root := tree.AddRoot(fmt.Sprintf("%s  (%d)", rel, len(hits)))
						for _, hit := range hits {
							root.AddChild(fmt.Sprintf("Page %d: %s", hit.Page+1, hit.Text)).SetData(folderHit{path, hit.Page})
						}
						if tree.ItemCount() < 200 {
							root.Expand(true)
						}
					})
				},
				func(done, total int) {
					if done%8 != 0 && done != total {
						return
					}
					a.post(func() {
						if !closed {
							setWindowText(status.Hwnd(), fmt.Sprintf("Reading file %d of %d...", done, total))
						}
					})
				})
			a.post(func() {
				if closed {
					return
				}
				text := fmt.Sprintf("\"%s\" is in %d of %d files, on %d lines.", needle, res.Found, res.Files, res.Hits)
				if res.Found == 0 {
					text = fmt.Sprintf("\"%s\" is in none of the %d files.", needle, res.Files)
				}
				if res.Skipped > 0 {
					text += fmt.Sprintf(" %d could not be read.", res.Skipped)
				}
				setWindowText(status.Hwnd(), text)
			})
		}()
	})
	f.wnd.ShowModal()
	closed = true
	stop.Store(true)
	if chosen == nil {
		return
	}
	a.opts = Options{Search: needle, page: chosen.page + 1}
	if d := a.open(chosen.path); d.doc != nil && !d.loading {
		a.applyOptions(d)
	}
}

// showSignatures lists what the document says about its signatures.
func (a *App) showSignatures() {
	d := a.doc()
	if d == nil || d.doc == nil {
		return
	}
	list := d.doc.Signatures()
	if len(list) == 0 {
		a.wnd.Hwnd().MessageBox("This document is not signed.", "Signatures", co.MB_ICONINFORMATION)
		return
	}
	var sb strings.Builder
	sb.WriteString("This is what the document says about its signatures. pdf4win does not\r\ncheck them: it cannot tell whether a signature is real or whether the\r\ndocument was changed after it was signed.\r\n")
	for i, s := range list {
		fmt.Fprintf(&sb, "\r\nSignature %d\r\n", i+1)
		row := func(name, value string) {
			if value != "" {
				fmt.Fprintf(&sb, "    %-10s %s\r\n", name+":", value)
			}
		}
		row("Signed by", s.Signer)
		if !s.Time.IsZero() {
			row("Time", s.Time.Local().Format("2006-01-02 15:04"))
		}
		row("Reason", s.Reason)
		row("Place", s.Location)
		row("Field", s.Field)
		if s.Page >= 0 {
			row("Page", d.label(s.Page))
		}
	}
	a.textDialog("Signatures", sb.String(), 520, 360, true)
}
