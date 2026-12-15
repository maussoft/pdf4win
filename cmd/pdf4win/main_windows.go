// Command pdf4win is a PDF reader for Windows in pure Go: it shows PDF
// files and e-books, searches and prints them, and adds annotations and
// fills in forms.
package main

import (
	"fmt"
	"os"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"

	_ "github.com/maussoft/pdf4win/internal/aspose" // writes PDF files
	"github.com/maussoft/pdf4win/internal/diag"
	_ "github.com/maussoft/pdf4win/internal/folio"    // reads documents
	_ "github.com/maussoft/pdf4win/internal/pictures" // reads pictures and comic books
	"github.com/maussoft/pdf4win/internal/ui"
	"github.com/maussoft/pdf4win/internal/update"
	"github.com/rodrigocfd/windigo/co"
	wui "github.com/rodrigocfd/windigo/ui"
	"github.com/rodrigocfd/windigo/win"
)

// version is set at build time by release.sh (-ldflags -X main.version=...).
var version = "dev"

func main() {
	runtime.LockOSThread() // the Win32 GUI is single-threaded
	diag.Start("pdf4win", version, update.Verify)

	defer func() {
		if r := recover(); r != nil {
			diag.Crash(r, debug.Stack())
			wui.MsgError(nil, "pdf4win", "pdf4win crashed", fmt.Sprintf("%v\n\n%s", r, debug.Stack()))
			os.Exit(2)
		}
	}()

	// COM is needed for the file dialogs and for reading aloud.
	win.CoInitializeEx(co.COINIT_APARTMENTTHREADED | co.COINIT_DISABLE_OLE1DDE)
	defer win.CoUninitialize()

	diag.Exit(ui.Run(version, parseArgs(os.Args[1:])))
}

// parseArgs reads the command line. The options are those of SumatraPDF,
// so that editors and scripts that start that program can start this one:
//
//	pdf4win [options] file...
//	  -page N                 show page N (a number or a label of the document)
//	  -named-dest NAME        show a named destination
//	  -zoom Z                 "fit page", "fit width" or a percentage
//	  -view V                 "single page", "facing", "book view", or "continuous ..."
//	  -search TEXT            search for a text
//	  -forward-search F L     show what line L of source file F became (SyncTeX)
//	  -fullscreen             start full screen
//	  -presentation           start as a presentation
//	  -print-to-default       print on the default printer and leave
//	  -new-window             do not use a window that is open
//	  -reuse-instance         use a window that is open (the default)
//	  -exec NAME              run a command by its name, such as view.facing
//	  --demo                  show a document that is made on the spot
func parseArgs(args []string) ui.Options {
	var opts ui.Options
	next := func(i *int) string {
		if *i+1 < len(args) {
			*i++
			return args[*i]
		}
		return ""
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !strings.HasPrefix(arg, "-") && !(strings.HasPrefix(arg, "/") && len(arg) < 20 && !strings.ContainsAny(arg[1:], `/\.`)) {
			opts.Paths = append(opts.Paths, arg)
			continue
		}
		switch strings.ToLower(strings.TrimLeft(arg, "-/")) {
		case "page":
			opts.Page = next(&i)
		case "named-dest", "nameddest":
			opts.NamedDest = next(&i)
		case "zoom":
			opts.Zoom = next(&i)
		case "view":
			opts.View = next(&i)
		case "search":
			opts.Search = next(&i)
		case "forward-search", "fwdsearch":
			opts.Source = next(&i)
			opts.Line, _ = strconv.Atoi(next(&i))
		case "fullscreen":
			opts.Fullscreen = true
		case "presentation":
			opts.Presentation = true
		case "print-to-default", "p":
			opts.Print = true
		case "new-window":
			opts.NewWindow = true
		case "reuse-instance":
		case "exec":
			opts.Exec = append(opts.Exec, next(&i))
		case "demo":
			opts.Demo = true
		case "inverse-search":
			opts.InverseSearch = next(&i)
		default:
			// An option that is not known is not a file to open.
		}
	}
	return opts
}
