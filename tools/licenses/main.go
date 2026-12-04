// Command licenses checks the licenses of everything that is compiled into
// pdf4win.exe and writes the notices file that ships with it.
//
//	go run ./tools/licenses                             # the table, and exit code 1 on a license that is not allowed
//	go run ./tools/licenses -o THIRD-PARTY-NOTICES.txt  # the notices file as well
//	go run ./tools/licenses ./internal/...              # other packages than ./cmd/pdf4win
//
// It asks "go list -deps" which modules the Windows build of the packages
// uses, finds the license file of each in the module cache and tells from
// its text which license it is. MIT, BSD-2-Clause, BSD-3-Clause and
// Apache-2.0 are allowed; anything else, a copyleft license such as the MPL
// or the GPL included, and a module without a license file, is an error that
// names the module. Run it in release.sh and in CI, so that a new dependency
// with another license stops the release.
//
// The notices file has, for every module, its license text and its NOTICE
// file when it has one, which Apache-2.0 asks to ship. It also has the
// license of Go itself, whose runtime and standard library are in the exe,
// and of the Fluent icons. License files next to files that a package
// embeds are included too: that is how the substitute fonts in Aspose.PDF
// FOSS, under the SIL Open Font License, get listed. The file has no dates
// and is sorted, so it only changes when the dependencies do.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// Module is a module that is compiled in, with what was found of its
// license.
type Module struct {
	Path    string
	Version string
	Dir     string
	License string   // the SPDX name, or what it looks like, or "unknown"
	Text    string   // the license file
	Notices []Extra  // NOTICE files
	Nested  []Extra  // license files next to embedded files and in third_party
	Note    string   // something the notices file should say about the module
	embeds  []string // directories of embedded files
}

// Extra is one more file of a module that the notices file shows.
type Extra struct {
	Name    string // the path in the module, with slashes
	License string // of a nested license file
	Text    string
}

func main() {
	out := flag.String("o", "", "write the notices to this `file`")
	goos := flag.String("goos", "windows", "the GOOS the packages are listed for")
	goarch := flag.String("goarch", "amd64", "the GOARCH the packages are listed for")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: licenses [-o file] [-goos os] [-goarch arch] [packages]")
		flag.PrintDefaults()
	}
	flag.Parse()
	pkgs := flag.Args()
	if len(pkgs) == 0 {
		pkgs = []string{"./cmd/pdf4win"}
	}

	mods, err := list(pkgs, *goos, *goarch)
	if err != nil {
		fmt.Fprintln(os.Stderr, "licenses:", err)
		os.Exit(1)
	}
	for i := range mods {
		inspect(&mods[i])
	}
	mods = append(mods, goModule())
	if icons, ok := iconsModule(); ok {
		mods = append(mods, icons)
	}

	printTable(os.Stdout, mods)
	bad := problems(mods)
	for _, p := range bad {
		fmt.Fprintln(os.Stderr, "licenses:", p)
	}
	if len(bad) > 0 {
		fmt.Fprintf(os.Stderr, "licenses: allowed are %s\n", strings.Join(allowedNames(), ", "))
		os.Exit(1)
	}
	if *out != "" {
		if err := os.WriteFile(*out, []byte(notices(mods)), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, "licenses:", err)
			os.Exit(1)
		}
	}
}

// list asks the go command for the modules behind the packages and
// everything they import, for one operating system and processor.
func list(pkgs []string, goos, goarch string) ([]Module, error) {
	args := append([]string{"list", "-deps", "-json=ImportPath,Dir,Standard,Module,EmbedFiles"}, pkgs...)
	cmd := exec.Command("go", args...)
	cmd.Env = append(os.Environ(), "GOOS="+goos, "GOARCH="+goarch, "CGO_ENABLED=0")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	data, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list: %v\n%s", err, strings.TrimSpace(stderr.String()))
	}
	return parseList(bytes.NewReader(data))
}

// listed is the part of the output of "go list -json" that is used.
type listed struct {
	Dir        string
	Standard   bool
	EmbedFiles []string
	Module     *struct {
		Path, Version, Dir string
		Main               bool
		Replace            *struct{ Path, Version, Dir string }
	}
}

// parseList reads the stream of packages that "go list -json" prints and
// returns their modules, sorted, without the standard library and the main
// module.
func parseList(r io.Reader) ([]Module, error) {
	byPath := map[string]*Module{}
	dec := json.NewDecoder(r)
	for {
		var p listed
		if err := dec.Decode(&p); err == io.EOF {
			break
		} else if err != nil {
			return nil, err
		}
		if p.Standard || p.Module == nil || p.Module.Main {
			continue
		}
		m := byPath[p.Module.Path]
		if m == nil {
			m = &Module{Path: p.Module.Path, Version: p.Module.Version, Dir: p.Module.Dir}
			if r := p.Module.Replace; r != nil {
				if r.Dir != "" {
					m.Dir = r.Dir
				}
				if r.Version != "" {
					m.Version = r.Version
				}
			}
			byPath[m.Path] = m
		}
		for _, f := range p.EmbedFiles {
			dir := filepath.Dir(filepath.Join(p.Dir, f))
			if !contains(m.embeds, dir) {
				m.embeds = append(m.embeds, dir)
			}
		}
	}
	mods := make([]Module, 0, len(byPath))
	for _, m := range byPath {
		sort.Strings(m.embeds)
		mods = append(mods, *m)
	}
	sort.Slice(mods, func(i, j int) bool { return mods[i].Path < mods[j].Path })
	return mods, nil
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// notes are remarks for the notices file about what a module carries
// without a license file of its own.
var notes = map[string]string{
	"github.com/aspose-pdf-foss/aspose-pdf-foss-for-go": "This module embeds the Adobe CMap resources (cjk_cmaps), " +
		"which its source describes as BSD licensed and Copyright Adobe; it ships no license file for them.",
}

// inspect reads the license, the notices and the nested licenses of a
// module from its directory.
func inspect(m *Module) {
	m.License = "unknown"
	m.Note = notes[m.Path]
	entries, _ := os.ReadDir(m.Dir)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(m.Dir, e.Name()))
		if err != nil {
			continue
		}
		switch {
		case isLicenseName(e.Name()) && m.Text == "":
			m.Text = clean(data)
			m.License = Classify(m.Text)
		case isLicenseName(e.Name()):
			// A second license file: all of them have to be allowed.
			text := clean(data)
			m.Nested = append(m.Nested, Extra{Name: e.Name(), License: Classify(text), Text: text})
		case isNoticeName(e.Name()):
			m.Notices = append(m.Notices, Extra{Name: e.Name(), Text: clean(data)})
		}
	}
	// License files in the folders of embedded files, and what a module
	// keeps in third_party about the parts it took from elsewhere.
	dirs := append([]string{}, m.embeds...)
	dirs = append(dirs, filepath.Join(m.Dir, "third_party"))
	for _, dir := range dirs {
		if dir == m.Dir {
			continue
		}
		rel, err := filepath.Rel(m.Dir, dir)
		if err != nil || strings.HasPrefix(rel, "..") {
			continue
		}
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if e.IsDir() || !(isLicenseName(e.Name()) || isNoticeName(e.Name()) || isThirdParty(rel, e.Name())) {
				continue
			}
			data, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				continue
			}
			x := Extra{Name: filepath.ToSlash(filepath.Join(rel, e.Name())), Text: clean(data)}
			if strings.Contains(strings.ToUpper(e.Name()), "NOTICE") {
				m.Notices = append(m.Notices, x)
				continue
			}
			x.License = Classify(x.Text)
			// The Open Font License is not on the list, but it is what
			// free fonts come with and it allows bundling them. It is
			// accepted for fonts that a module embeds, and for nothing else.
			if x.License == "OFL-1.1" && !hasFonts(dir) {
				x.License = "OFL-1.1 (not for fonts)"
			}
			m.Nested = append(m.Nested, x)
		}
	}
}

// isThirdParty reports whether a file in a third_party folder is a text
// about licensing.
func isThirdParty(rel, name string) bool {
	if filepath.Base(rel) != "third_party" {
		return false
	}
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".txt" || ext == ".md" || ext == ""
}

func isLicenseName(name string) bool {
	n := strings.ToLower(name)
	for _, prefix := range []string{"license", "licence", "copying", "unlicense"} {
		if strings.HasPrefix(n, prefix) {
			return true
		}
	}
	return false
}

func isNoticeName(name string) bool {
	return strings.HasPrefix(strings.ToLower(name), "notice")
}

// hasFonts reports whether a folder holds font files.
func hasFonts(dir string) bool {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		switch strings.ToLower(filepath.Ext(e.Name())) {
		case ".ttf", ".otf", ".ttc", ".woff", ".woff2":
			return true
		}
	}
	return false
}

// clean gives a text Unix line ends, no spaces at the ends of its lines and
// one newline at its end.
func clean(data []byte) string {
	s := strings.ReplaceAll(string(data), "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.TrimPrefix(s, "\uFEFF")
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t")
	}
	return strings.Trim(strings.Join(lines, "\n"), "\n") + "\n"
}

// allowed are the licenses a module may have.
var allowed = map[string]bool{"MIT": true, "BSD-2-Clause": true, "BSD-3-Clause": true, "Apache-2.0": true}

func allowedNames() []string {
	names := make([]string, 0, len(allowed))
	for n := range allowed {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Classify tells from the text of a license file which license it is: one
// of the allowed names, the name of a license that is not allowed, or
// "unknown". The licenses that are not allowed are looked for first, so a
// file with the text of two licenses is never taken for the friendlier one.
func Classify(text string) string {
	t := strings.Join(strings.Fields(strings.ToLower(text)), " ")
	has := func(s string) bool { return strings.Contains(t, s) }
	switch {
	case has("gnu affero general public license"):
		return "AGPL"
	case has("gnu lesser general public license"), has("gnu library general public license"):
		return "LGPL"
	case has("gnu general public license"):
		return "GPL"
	case has("mozilla public license"):
		return "MPL"
	case has("eclipse public license"):
		return "EPL"
	case has("common development and distribution license"):
		return "CDDL"
	case has("european union public licence"):
		return "EUPL"
	case has("sil open font license"):
		return "OFL-1.1"
	case has("creative commons"), has("creativecommons.org"):
		return "CC"
	case has("this is free and unencumbered software released into the public domain"):
		return "Unlicense"
	case has("business source license"), has("server side public license"), has("commons clause"):
		return "source-available"
	}
	switch {
	case has("apache license") && has("version 2.0") && has("terms and conditions for use, reproduction, and distribution"):
		return "Apache-2.0"
	case has("permission is hereby granted, free of charge, to any person obtaining a copy") &&
		has("the above copyright notice and this permission notice") && has("without warranty of any kind"):
		return "MIT"
	case has("redistribution and use in source and binary forms") && has("redistributions in binary form must reproduce"):
		switch {
		case has("all advertising materials mentioning features"):
			return "BSD-4-Clause"
		case has("neither the name"), has("the names of its contributors may"), has("the name of the author may not be used"):
			return "BSD-3-Clause"
		}
		return "BSD-2-Clause"
	case has("permission to use, copy, modify, and/or distribute this software for any purpose"),
		has("permission to use, copy, modify, and distribute this software for any purpose"):
		return "ISC"
	}
	return "unknown"
}

// goLicense is the license of Go, whose runtime and standard library are a
// part of every Go program. It is kept here because not every Go
// installation comes with the file.
const goLicense = `Copyright 2009 The Go Authors.

Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are
met:

   * Redistributions of source code must retain the above copyright
notice, this list of conditions and the following disclaimer.
   * Redistributions in binary form must reproduce the above
copyright notice, this list of conditions and the following disclaimer
in the documentation and/or other materials provided with the
distribution.
   * Neither the name of Google LLC nor the names of its
contributors may be used to endorse or promote products derived from
this software without specific prior written permission.

THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS
"AS IS" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT
LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR
A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT
OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,
SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT
LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,
DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY
THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT
(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE
OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.
`

// goName and iconsName are the two entries that are not modules. They sort
// after the modules, in this order.
const (
	goName    = "Go runtime and standard library"
	iconsName = "Fluent UI System Icons"
)

func goModule() Module {
	return Module{Path: goName, License: Classify(goLicense), Text: goLicense}
}

// iconsModule is the license of the toolbar icons, which are in the
// repository as SVG files with their license next to them.
func iconsModule() (Module, bool) {
	root := "."
	if out, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}").Output(); err == nil {
		root = strings.TrimSpace(string(out))
	}
	data, err := os.ReadFile(filepath.Join(root, "internal", "icons", "svg", "LICENSE"))
	if err != nil {
		return Module{}, false
	}
	text := clean(data)
	return Module{Path: iconsName, License: Classify(text), Text: text,
		Note: "The toolbar icons, from github.com/microsoft/fluentui-system-icons."}, true
}

// problems lists what is wrong with the licenses, one line for each.
func problems(mods []Module) []string {
	var out []string
	for _, m := range mods {
		name := strings.TrimSpace(m.Path + " " + m.Version)
		switch {
		case m.Text == "":
			out = append(out, name+": no license file found")
		case !allowed[m.License]:
			out = append(out, fmt.Sprintf("%s: the license %s is not allowed", name, m.License))
		}
		for _, x := range m.Nested {
			if !allowed[x.License] && x.License != "OFL-1.1" {
				out = append(out, fmt.Sprintf("%s: %s: the license %s is not allowed", name, x.Name, x.License))
			}
		}
	}
	return out
}

// summary is the license column of the table: the license of the module
// with, between brackets, what else the notices file has of it.
func summary(m Module) string {
	var more []string
	for _, x := range m.Notices {
		more = append(more, x.Name)
	}
	for _, x := range m.Nested {
		more = append(more, x.Name+": "+x.License)
	}
	if len(more) == 0 {
		return m.License
	}
	return m.License + " (" + strings.Join(more, ", ") + ")"
}

func printTable(w io.Writer, mods []Module) {
	width := [2]int{len("MODULE"), len("VERSION")}
	for _, m := range mods {
		width[0] = max(width[0], len(m.Path))
		width[1] = max(width[1], len(m.Version))
	}
	fmt.Fprintf(w, "%-*s  %-*s  %s\n", width[0], "MODULE", width[1], "VERSION", "LICENSE")
	for _, m := range mods {
		fmt.Fprintf(w, "%-*s  %-*s  %s\n", width[0], m.Path, width[1], m.Version, summary(m))
	}
}

const rule = "--------------------------------------------------------------------------------\n"

// notices returns the text of the notices file.
func notices(mods []Module) string {
	var sb strings.Builder
	sb.WriteString("Third-party notices for pdf4win\n")
	sb.WriteString("===============================\n\n")
	sb.WriteString("pdf4win is released under the MIT License. The program includes the software\n")
	sb.WriteString("below. Each part is listed with its license and the notices that come with it.\n\n")
	for _, m := range mods {
		fmt.Fprintf(&sb, "  %s: %s\n", strings.TrimSpace(m.Path+" "+m.Version), m.License)
	}
	sb.WriteString("\n")
	for _, m := range mods {
		sb.WriteString(rule)
		sb.WriteString(strings.TrimSpace(m.Path+" "+m.Version) + "\n")
		sb.WriteString("License: " + m.License + "\n")
		if m.Note != "" {
			sb.WriteString(wrap(m.Note, 80))
		}
		sb.WriteString(rule + "\n")
		sb.WriteString(m.Text)
		for _, x := range m.Notices {
			fmt.Fprintf(&sb, "\n%s of %s:\n\n", x.Name, m.Path)
			sb.WriteString(x.Text)
		}
		for _, x := range m.Nested {
			fmt.Fprintf(&sb, "\n%s of %s (%s):\n\n", x.Name, m.Path, x.License)
			sb.WriteString(x.Text)
		}
		sb.WriteString("\n")
	}
	return sb.String()
}

// wrap breaks a line of text into lines of at most width characters.
func wrap(s string, width int) string {
	var sb strings.Builder
	n := 0
	for _, word := range strings.Fields(s) {
		if n > 0 && n+1+len(word) > width {
			sb.WriteString("\n")
			n = 0
		}
		if n > 0 {
			sb.WriteString(" ")
			n++
		}
		sb.WriteString(word)
		n += len(word)
	}
	sb.WriteString("\n")
	return sb.String()
}
