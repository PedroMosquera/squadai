package tokenizer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const o200kURL = "https://openaipublic.blob.core.windows.net/encodings/o200k_base.tiktoken"

func TestPinnedLoader_LoadsVendoredO200k_AC_6(t *testing.T) {
	ranks, err := PinnedLoader("testdata").LoadTiktokenBpe(o200kURL)
	if err != nil {
		t.Fatalf("vendored o200k_base rejected: %v", err)
	}
	if len(ranks) != 199998 {
		t.Errorf("o200k_base ranks = %d, want 199998", len(ranks))
	}
	if r, ok := ranks["hello"]; !ok || r != 24912 {
		t.Errorf(`rank of "hello" = %d (present %v), want 24912`, r, ok)
	}
}

func TestPinnedLoader_RejectsDictionaryWithWrongDigest_AC_6(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "o200k_base.tiktoken"), []byte("YQ== 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := PinnedLoader(dir).LoadTiktokenBpe(o200kURL)
	if err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Errorf("tampered dictionary: err = %v, want a SHA-256 mismatch", err)
	}
}

func TestPinnedLoader_MissingDictionaryFails_AC_6(t *testing.T) {
	if _, err := PinnedLoader(t.TempDir()).LoadTiktokenBpe(o200kURL); err == nil {
		t.Error("missing dictionary: err = nil, want an error")
	}
}

func TestPinnedLoader_RefusesEncodingWithoutPinnedDigest_AC_6(t *testing.T) {
	_, err := PinnedLoader("testdata").LoadTiktokenBpe("https://openaipublic.blob.core.windows.net/encodings/cl100k_base.tiktoken")
	if err == nil || !strings.Contains(err.Error(), "no pinned") {
		t.Errorf("unpinned encoding: err = %v, want a no pinned digest error", err)
	}
}
