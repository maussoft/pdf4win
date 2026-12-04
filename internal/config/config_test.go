package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestSaveAndLoad(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sub")
	if got := Load(dir); !reflect.DeepEqual(got, Default()) {
		t.Fatalf("without a file: %+v", got)
	}
	s := Default()
	s.Layout, s.Fit, s.Zoom, s.Width, s.Sidebar = "facing", "none", 1.5, 800, false
	s.Shortcuts = map[string]string{"view.zoom-in": "Ctrl+I"}
	s.Remember(Recent{Path: `C:\docs\a.pdf`, Page: 12, Zoom: 2, Opened: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)})
	if err := s.Save(dir); err != nil {
		t.Fatal(err)
	}
	if got := Load(dir); !reflect.DeepEqual(got, s) {
		t.Fatalf("got %+v, want %+v", got, s)
	}
	os.WriteFile(filepath.Join(dir, "settings.json"), []byte("{broken"), 0o600)
	if got := Load(dir); !reflect.DeepEqual(got, Default()) {
		t.Fatalf("with a broken file: %+v", got)
	}
	os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"layout":"spiral","zoom":900,"fit":"page","cacheMB":1}`), 0o600)
	if got := Load(dir); got.Layout != "single" || got.Zoom != 1 || got.Fit != "page" || got.CacheMB != 256 {
		t.Fatalf("with values that make no sense: %+v", got)
	}
}

func TestRecent(t *testing.T) {
	s := Default()
	day := func(d int) time.Time { return time.Date(2026, 12, d, 0, 0, 0, 0, time.UTC) }
	s.Remember(Recent{Path: `C:\a.pdf`, Opened: day(1)})
	s.Remember(Recent{Path: `C:\b.pdf`, Opened: day(2)})
	s.Remember(Recent{Path: `C:\c.pdf`, Opened: day(3)})
	s.Opened(`C:\a.pdf`, day(4))
	s.Opened(`c:\A.PDF`, day(5)) // the same file on Windows
	s.Opened(`C:\b.pdf`, day(6))
	if r := s.Find(`C:\a.pdf`); r == nil || r.Count != 2 || !r.Opened.Equal(day(5)) {
		t.Fatalf("a.pdf: %+v", r)
	}
	// Remembering the place keeps the count, and moves the file up.
	s.Remember(Recent{Path: `C:\a.pdf`, Page: 9})
	if r := s.Recent[0]; r.Path != `C:\a.pdf` || r.Page != 9 || r.Count != 2 || !r.Opened.Equal(day(5)) {
		t.Errorf("after remembering: %+v", r)
	}
	if len(s.Recent) != 3 {
		t.Errorf("%d recent files", len(s.Recent))
	}
	f := s.Frequent(2)
	if len(f) != 2 || f[0].Path != `C:\a.pdf` || f[1].Path != `C:\b.pdf` {
		t.Errorf("frequent: %+v", f)
	}
	s.Find(`C:\c.pdf`).Pinned = true
	if f := s.Frequent(1); f[0].Path != `C:\c.pdf` {
		t.Errorf("the pinned file is not first: %+v", f)
	}
	s.Forget(`C:\b.pdf`)
	if s.Find(`C:\b.pdf`) != nil || len(s.Recent) != 2 {
		t.Error("b.pdf was not forgotten")
	}
	for i := 0; i < MaxRecent+20; i++ {
		s.Remember(Recent{Path: filepath.Join("many", string(rune('a'+i%26)), string(rune('a'+i/26)))})
	}
	if len(s.Recent) != MaxRecent {
		t.Errorf("%d recent files", len(s.Recent))
	}
}
