package fileutil

import (
	"math/rand"
	"os"
	"path/filepath"
	"testing"
)

func TestReadText_GivesPlainLineEndings(t *testing.T) {
	for _, c := range []struct{ name, disk, want string }{
		{"windows", "a\r\nb\r\n", "a\nb\n"},
		{"plain", "a\nb\n", "a\nb\n"},
		{"mixed", "a\r\nb\n", "a\nb\n"},
		{"no line ending", "a\r", "a\r"},
		{"converted twice", "a\r\r\nb\r\r\r\n", "a\nb\n"},
		{"return inside a line", "a\rb\r\n", "a\rb\n"},
		{"empty", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "f.md")
			if err := os.WriteFile(path, []byte(c.disk), 0o644); err != nil {
				t.Fatal(err)
			}
			for name, read := range map[string]func(string) ([]byte, error){"ReadText": ReadText, "ReadFileOrEmpty": ReadFileOrEmpty} {
				got, err := read(path)
				if err != nil || string(got) != c.want {
					t.Errorf("%s = %q, %v; want %q", name, got, err, c.want)
				}
			}
		})
	}
	if _, err := ReadText(filepath.Join(t.TempDir(), "none")); !os.IsNotExist(err) {
		t.Errorf("missing file: %v", err)
	}
}

func TestWriteAtomic_KeepsWindowsLineEndings(t *testing.T) {
	for _, c := range []struct {
		name, disk, write, want string
		changed                 bool
	}{
		{"same text", "a\r\nb\r\n", "a\nb\n", "a\r\nb\r\n", false},
		{"other text", "a\r\nb\r\n", "a\nc\n", "a\r\nc\r\n", true},
		{"text with both", "a\r\nb\r\n", "a\r\nc\n", "a\r\nc\r\n", true},
		{"plain file", "a\nb\n", "a\nc\n", "a\nc\n", true},
		{"mixed file", "a\r\nb\n", "a\r\nc\n", "a\r\nc\n", true},
		{"mixed file, same text", "a\r\nb\n", "a\nb\n", "a\r\nb\n", false},
		{"line added to a mixed file", "a\r\nb\nc\r\n", "a\nnew\nb\nc\n", "a\r\nnew\r\nb\nc\r\n", true},
		{"same line with each ending", "a\n\r\na\r\n\n", "a\n\nb\na\n\n", "a\n\r\nb\na\r\n\n", true},
		{"blank lines gone above those of the user", "s\n\n\ne\n\r\nu\r\n\nv\n", "\nu\n\nv\n", "\r\nu\r\n\nv\n", true},
		{"blank lines added above those of the user", "s\ne\n\r\nu\r\n\nv\n", "s\n\n\ne\n\nu\n\nv\n", "s\n\n\ne\n\r\nu\r\n\nv\n", true},
		{"line converted twice", "a\r\r\nb\r\n", "a\nb\nc\n", "a\r\r\nb\r\nc\r\n", true},
		{"script", "#!/bin/sh\r\na\r\n", "#!/bin/sh\na\n", "#!/bin/sh\na\n", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "f.md")
			if err := os.WriteFile(path, []byte(c.disk), 0o644); err != nil {
				t.Fatal(err)
			}
			res, err := WriteAtomic("", path, []byte(c.write), 0o644)
			if err != nil || res.Changed != c.changed {
				t.Errorf("changed = %v, %v; want %v", res.Changed, err, c.changed)
			}
			if got, _ := os.ReadFile(path); string(got) != c.want {
				t.Errorf("file = %q, want %q", got, c.want)
			}
		})
	}
}

func TestRestoreFile_WritesTheVeryBytes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f.md")
	if err := os.WriteFile(path, []byte("a\r\nb\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := RestoreFile("", path, []byte("a\nb\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "a\nb\n" {
		t.Errorf("file = %q", got)
	}
}

func TestWriteAtomic_WhatItWritesReadsBackAsTheSameText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f.md")
	r := rand.New(rand.NewSource(1))
	text := func() string {
		b := make([]byte, r.Intn(12))
		for i := range b {
			b[i] = "ab\r\n\n"[r.Intn(5)]
		}
		return string(b)
	}
	for range 3000 {
		disk, content := text(), PlainText(text())
		if err := os.WriteFile(path, []byte(disk), 0o644); err != nil {
			t.Fatal(err)
		}
		now, err := ReadText(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := WriteAtomic("", path, now, 0o644); err != nil {
			t.Fatal(err)
		}
		if got, _ := os.ReadFile(path); string(got) != disk {
			t.Fatalf("writing the same text changed %q to %q", disk, got)
		}
		if _, err := WriteAtomic("", path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if got, err := ReadText(path); err != nil || string(got) != content {
			t.Fatalf("%q over %q reads back as %q, %v", content, disk, got, err)
		}
	}
}
