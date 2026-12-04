// Package config keeps the settings of pdf4win in
// %APPDATA%\pdf4win\settings.json: how the window was left, how documents
// are shown, and which files were read and where the reader was in each.
package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// MaxRecent is how many files are remembered.
const MaxRecent = 100

// Settings is everything that is remembered between runs.
type Settings struct {
	// The window, in pixels; a width of 0 lets Windows choose.
	X         int  `json:"x"`
	Y         int  `json:"y"`
	Width     int  `json:"width"`
	Height    int  `json:"height"`
	Maximized bool `json:"maximized"`

	Toolbar      bool   `json:"toolbar"`
	StatusBar    bool   `json:"statusBar"`
	Sidebar      bool   `json:"sidebar"`
	SidebarWidth int    `json:"sidebarWidth"` // at 96 DPI
	SidebarPanel string `json:"-"`            // "pages", "bookmarks", "comments" or "layers"; every start is with the pages

	// How a file that was not read before is shown.
	Layout      string  `json:"layout"` // "single", "facing" or "book"
	Continuous  bool    `json:"continuous"`
	RightToLeft bool    `json:"rightToLeft"`
	Fit         string  `json:"fit"`  // "width", "page" or "none"
	Zoom        float64 `json:"zoom"` // with fit "none": 1 is 100%

	// Theme is "system", "light" or "dark". InvertColors shows the pages
	// light on dark.
	Theme        string `json:"theme"`
	InvertColors bool   `json:"invertColors"`

	// BookFontSize is the size of the text of a book, in points.
	BookFontSize float64 `json:"bookFontSize"`

	MatchCase bool `json:"matchCase"`
	WholeWord bool `json:"wholeWord"`

	// Printing: PrintScale is "fit", "shrink" or "none".
	PrintScale    string `json:"printScale"`
	PrintPerSheet int    `json:"printPerSheet"` // pages on a side of a sheet; 0 is a booklet

	// Compress is what happens to the pictures in a smaller copy: "print",
	// "screen", "small" or "none".
	Compress string `json:"compress"`

	// Annotations: who makes them, and in which colour (RRGGBB).
	Author         string `json:"author"`
	HighlightColor string `json:"highlightColor"`
	InkColor       string `json:"inkColor"`
	Signature      string `json:"signature,omitempty"` // the picture that the signature tool puts on a page

	// RestoreSession opens the files that were open the last time.
	RestoreSession bool     `json:"restoreSession"`
	Session        []string `json:"session"`
	SessionActive  int      `json:"sessionActive"`

	// ReuseInstance opens a file from Explorer in the window that is there.
	ReuseInstance bool `json:"reuseInstance"`
	// AutoReload reads a file again when another program changed it.
	AutoReload bool `json:"autoReload"`
	// InverseSearch is the command that a double click starts for a file
	// made by LaTeX, with %f for the source file and %l for the line.
	InverseSearch string `json:"inverseSearch"`
	// CacheMB bounds the memory for rendered pages.
	CacheMB int `json:"cacheMB"`
	// Shortcuts gives commands other keys: "zoom.in": "Ctrl+I".
	Shortcuts map[string]string `json:"shortcuts,omitempty"`

	Recent    []Recent `json:"recent"`
	Favorites []Place  `json:"favorites"`
}

// Recent is a file that was read, with where the reader was.
type Recent struct {
	Path        string    `json:"path"`
	Opened      time.Time `json:"opened"`
	Count       int       `json:"count"`   // how many times it was opened
	Page        int       `json:"page"`    // counting from zero
	OffsetY     float64   `json:"offsetY"` // points from the top of that page
	Layout      string    `json:"layout"`
	Continuous  bool      `json:"continuous"`
	RightToLeft bool      `json:"rightToLeft"`
	Fit         string    `json:"fit"`
	Zoom        float64   `json:"zoom"`
	Turn        int       `json:"turn"`
	Pinned      bool      `json:"pinned"`
}

// Place is a favourite: a page of a file with a name.
type Place struct {
	Path string `json:"path"`
	Page int    `json:"page"`
	Name string `json:"name"`
}

// Default returns the settings of a first run.
func Default() *Settings {
	return &Settings{
		Toolbar: true, StatusBar: true, Sidebar: true, SidebarWidth: 240, SidebarPanel: "pages",
		Layout: "single", Continuous: true, Fit: "width", Zoom: 1,
		Theme: "system", BookFontSize: 12,
		PrintScale: "fit", PrintPerSheet: 1, Compress: "screen",
		HighlightColor: "FFE600", InkColor: "E81123",
		RestoreSession: true, ReuseInstance: true, AutoReload: true,
		CacheMB: 256,
	}
}

// Dir returns the folder of the settings file.
func Dir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "pdf4win"), nil
}

// Load reads the settings; without a readable file it returns the defaults.
func Load(dir string) *Settings {
	s := Default()
	data, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil {
		return s
	}
	if json.Unmarshal(data, s) != nil {
		return Default()
	}
	s.check()
	return s
}

// check puts values that make no sense back to the defaults, so that a
// settings file that was edited by hand cannot break the window.
func (s *Settings) check() {
	d := Default()
	oneOf := func(v *string, def string, allowed ...string) {
		for _, a := range allowed {
			if *v == a {
				return
			}
		}
		*v = def
	}
	oneOf(&s.Layout, d.Layout, "single", "facing", "book")
	oneOf(&s.Fit, d.Fit, "width", "page", "none")
	oneOf(&s.Theme, d.Theme, "system", "light", "dark")
	oneOf(&s.PrintScale, d.PrintScale, "fit", "shrink", "none")
	oneOf(&s.Compress, d.Compress, "print", "screen", "small", "none")
	if s.Zoom < 0.1 || s.Zoom > 64 {
		s.Zoom = d.Zoom
	}
	if s.SidebarWidth < 100 || s.SidebarWidth > 2000 {
		s.SidebarWidth = d.SidebarWidth
	}
	if s.BookFontSize < 6 || s.BookFontSize > 48 {
		s.BookFontSize = d.BookFontSize
	}
	if s.CacheMB < 32 || s.CacheMB > 8192 {
		s.CacheMB = d.CacheMB
	}
	switch s.PrintPerSheet {
	case 0, 1, 2, 4, 6, 9, 16:
	default:
		s.PrintPerSheet = 1
	}
	if len(s.HighlightColor) != 6 {
		s.HighlightColor = d.HighlightColor
	}
	if len(s.InkColor) != 6 {
		s.InkColor = d.InkColor
	}
	if len(s.Recent) > MaxRecent {
		s.Recent = s.Recent[:MaxRecent]
	}
}

// Save writes the settings.
func (s *Settings) Save(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, "settings.json.tmp")
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, "settings.json"))
}

func samePath(a, b string) bool { return strings.EqualFold(filepath.Clean(a), filepath.Clean(b)) }

// Find returns what is remembered of a file, or nil.
func (s *Settings) Find(path string) *Recent {
	for i := range s.Recent {
		if samePath(s.Recent[i].Path, path) {
			return &s.Recent[i]
		}
	}
	return nil
}

// Remember puts a file at the front of the recent files, with where the
// reader is. A file that was there keeps its count and its pin.
func (s *Settings) Remember(r Recent) {
	for i := range s.Recent {
		if samePath(s.Recent[i].Path, r.Path) {
			r.Count, r.Pinned = s.Recent[i].Count, s.Recent[i].Pinned
			if r.Opened.IsZero() {
				r.Opened = s.Recent[i].Opened
			}
			s.Recent = append(s.Recent[:i], s.Recent[i+1:]...)
			break
		}
	}
	s.Recent = append([]Recent{r}, s.Recent...)
	if len(s.Recent) > MaxRecent {
		s.Recent = s.Recent[:MaxRecent]
	}
}

// Opened counts one more reading of a file.
func (s *Settings) Opened(path string, now time.Time) {
	if r := s.Find(path); r != nil {
		r.Count++
		r.Opened = now
	}
}

// Forget takes a file out of the recent files.
func (s *Settings) Forget(path string) {
	for i := range s.Recent {
		if samePath(s.Recent[i].Path, path) {
			s.Recent = append(s.Recent[:i], s.Recent[i+1:]...)
			return
		}
	}
}

// Frequent returns the files for the home page: the pinned ones first, then
// the ones that were opened most, and of those the latest first.
func (s *Settings) Frequent(n int) []Recent {
	out := append([]Recent(nil), s.Recent...)
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Pinned != b.Pinned {
			return a.Pinned
		}
		if a.Count != b.Count {
			return a.Count > b.Count
		}
		return a.Opened.After(b.Opened)
	})
	if len(out) > n {
		out = out[:n]
	}
	return out
}
