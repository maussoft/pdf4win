package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const mitSample = `MIT License

Copyright (c) 2026 Somebody

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED.
`

const bsd2Sample = `Copyright (c) 2020, Somebody
All rights reserved.

Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are met:

1. Redistributions of source code must retain the above copyright notice, this
   list of conditions and the following disclaimer.
2. Redistributions in binary form must reproduce the above copyright notice,
   this list of conditions and the following disclaimer in the documentation
   and/or other materials provided with the distribution.

THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS "AS IS".
`

const bsd3Clause = `
3. Neither the name of the copyright holder nor the names of its
   contributors may be used to endorse or promote products derived from
   this software without specific prior written permission.
`

const bsd4Clause = `
3. All advertising materials mentioning features or use of this software must
   display the following acknowledgement: This product includes software
   developed by Somebody.
`

const apacheSample = `
                                 Apache License
                           Version 2.0, January 2004
                        http://www.apache.org/licenses/

   TERMS AND CONDITIONS FOR USE, REPRODUCTION, AND DISTRIBUTION

   1. Definitions.
`

func TestClassify(t *testing.T) {
	tests := []struct{ want, text string }{
		{"MIT", mitSample},
		{"MIT", strings.ReplaceAll(mitSample, "\n", "\r\n")},
		{"MIT", strings.TrimPrefix(mitSample, "MIT License\n\n")},
		{"BSD-2-Clause", bsd2Sample},
		{"BSD-3-Clause", bsd2Sample + bsd3Clause},
		{"BSD-3-Clause", goLicense},
		{"BSD-4-Clause", bsd2Sample + bsd4Clause + bsd3Clause},
		{"Apache-2.0", apacheSample},
		{"MPL", "Mozilla Public License Version 2.0\n==================================\n\n1. Definitions"},
		{"GPL", "GNU GENERAL PUBLIC LICENSE\nVersion 3, 29 June 2007"},
		{"LGPL", "GNU LESSER GENERAL PUBLIC LICENSE\nVersion 2.1, February 1999"},
		{"AGPL", "GNU AFFERO GENERAL PUBLIC LICENSE\nVersion 3, 19 November 2007"},
		{"OFL-1.1", "SIL OPEN FONT LICENSE Version 1.1 - 26 February 2007"},
		{"ISC", "Permission to use, copy, modify, and/or distribute this software for any purpose with or without fee is hereby granted"},
		{"Unlicense", "This is free and unencumbered software released into the public domain."},
		// Two licenses in one file: the one that is not allowed wins.
		{"GPL", mitSample + "\nAlternatively, under the GNU General Public License version 2.\n"},
		{"unknown", "All rights reserved. Do not copy."},
		{"unknown", ""},
	}
	for _, tt := range tests {
		if got := Classify(tt.text); got != tt.want {
			t.Errorf("Classify(%.40q...) = %s, want %s", tt.text, got, tt.want)
		}
	}
	for _, name := range []string{"MPL", "GPL", "LGPL", "AGPL", "OFL-1.1", "ISC", "BSD-4-Clause", "Unlicense", "unknown"} {
		if allowed[name] {
			t.Errorf("%s is allowed", name)
		}
	}
}

func TestParseList(t *testing.T) {
	const out = `{"Dir": "/go/src/fmt", "ImportPath": "fmt", "Standard": true}
{"Dir": "/mod/b@v1.2.0/sub", "ImportPath": "example.com/b/sub", "EmbedFiles": ["fonts/a.ttf", "fonts/b.ttf"],
 "Module": {"Path": "example.com/b", "Version": "v1.2.0", "Dir": "/mod/b@v1.2.0"}}
{"Dir": "/mod/b@v1.2.0", "ImportPath": "example.com/b",
 "Module": {"Path": "example.com/b", "Version": "v1.2.0", "Dir": "/mod/b@v1.2.0"}}
{"Dir": "/mod/a@v0.1.0", "ImportPath": "example.com/a",
 "Module": {"Path": "example.com/a", "Version": "v0.1.0", "Dir": "/mod/a@v0.1.0",
  "Replace": {"Path": "example.com/fork", "Version": "v0.1.1", "Dir": "/mod/fork@v0.1.1"}}}
{"Dir": "/src/app", "ImportPath": "example.com/app", "Module": {"Path": "example.com/app", "Main": true, "Dir": "/src/app"}}
`
	mods, err := parseList(strings.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	if len(mods) != 2 || mods[0].Path != "example.com/a" || mods[1].Path != "example.com/b" {
		t.Fatalf("modules: %+v", mods)
	}
	if mods[0].Version != "v0.1.1" || mods[0].Dir != "/mod/fork@v0.1.1" {
		t.Errorf("the replaced module: %+v", mods[0])
	}
	if len(mods[1].embeds) != 1 || mods[1].embeds[0] != filepath.Join("/mod/b@v1.2.0/sub", "fonts") {
		t.Errorf("the folders of embedded files: %v", mods[1].embeds)
	}
}

// write makes the files of a module in a new folder.
func write(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestInspectAndNotices(t *testing.T) {
	ofl := "This Font Software is licensed under the SIL Open Font License, Version 1.1.\n"
	withFonts := write(t, map[string]string{
		"LICENSE":                 mitSample,
		"main.go":                 "package x\n",
		"fonts/LICENSE.txt":       ofl,
		"fonts/a.ttf":             "font",
		"third_party/X-NOTICE.md": "The table comes from elsewhere.\n",
		"third_party/APACHE.txt":  apacheSample,
		"testdata/LICENSE":        "GNU GENERAL PUBLIC LICENSE",
	})
	apache := write(t, map[string]string{"LICENSE.md": apacheSample, "NOTICE": "Made by somebody.\r\n"})
	copyleft := write(t, map[string]string{"COPYING": "Mozilla Public License Version 2.0"})
	bare := write(t, map[string]string{"README.md": "no license here"})
	misused := write(t, map[string]string{"LICENSE": mitSample, "data/LICENSE": ofl, "data/words.txt": "words"})

	mods := []Module{
		{Path: "example.com/apache", Version: "v1.0.0", Dir: apache},
		{Path: "example.com/fonts", Version: "v0.3.0", Dir: withFonts, embeds: []string{filepath.Join(withFonts, "fonts")}},
	}
	for i := range mods {
		inspect(&mods[i])
	}
	if m := mods[0]; m.License != "Apache-2.0" || len(m.Notices) != 1 || m.Notices[0].Text != "Made by somebody.\n" {
		t.Errorf("the Apache module: %+v", m)
	}
	m := mods[1]
	if m.License != "MIT" || len(m.Notices) != 1 || m.Notices[0].Name != "third_party/X-NOTICE.md" {
		t.Errorf("the module with fonts: %+v", m)
	}
	if len(m.Nested) != 2 || m.Nested[0].Name != "fonts/LICENSE.txt" || m.Nested[0].License != "OFL-1.1" ||
		m.Nested[1].Name != "third_party/APACHE.txt" || m.Nested[1].License != "Apache-2.0" {
		t.Errorf("the nested licenses: %+v", m.Nested)
	}
	if bad := problems(mods); len(bad) != 0 {
		t.Errorf("problems: %v", bad)
	}

	mods = append(mods, goModule())
	text := notices(mods)
	if text != notices(mods) {
		t.Error("the notices are not the same twice")
	}
	for _, want := range []string{
		"example.com/apache v1.0.0\nLicense: Apache-2.0\n",
		"NOTICE of example.com/apache:\n\nMade by somebody.\n",
		"fonts/LICENSE.txt of example.com/fonts (OFL-1.1):\n\nThis Font Software",
		"third_party/X-NOTICE.md of example.com/fonts:\n\nThe table comes from elsewhere.\n",
		"third_party/APACHE.txt of example.com/fonts (Apache-2.0):\n",
		goName + "\nLicense: BSD-3-Clause\n",
		"Copyright 2009 The Go Authors.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the notices do not have %q", want)
		}
	}
	if strings.Contains(text, "\r") || strings.Contains(text, "GENERAL PUBLIC") {
		t.Error("the notices have a carriage return or the license of test data")
	}
	// Every part has its own text in full, also when two are the same.
	if strings.Count(text, "TERMS AND CONDITIONS FOR USE") != 2 {
		t.Error("the Apache text is not there for both")
	}

	// What is not allowed is named.
	wrong := []Module{
		{Path: "example.com/copyleft", Version: "v2.0.0", Dir: copyleft},
		{Path: "example.com/bare", Version: "v0.0.1", Dir: bare},
		{Path: "example.com/misused", Version: "v0.0.2", Dir: misused, embeds: []string{filepath.Join(misused, "data")}},
	}
	for i := range wrong {
		inspect(&wrong[i])
	}
	bad := strings.Join(problems(wrong), "\n")
	for _, want := range []string{
		"example.com/copyleft v2.0.0: the license MPL is not allowed",
		"example.com/bare v0.0.1: no license file found",
		"example.com/misused v0.0.2: data/LICENSE: the license OFL-1.1 (not for fonts) is not allowed",
	} {
		if !strings.Contains(bad, want) {
			t.Errorf("the problems do not have %q:\n%s", want, bad)
		}
	}
}

func TestWrap(t *testing.T) {
	if got := wrap("one two three four", 9); got != "one two\nthree\nfour\n" {
		t.Errorf("wrap: %q", got)
	}
}
