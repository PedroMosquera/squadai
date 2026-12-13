package tokenizer

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"

	"github.com/pkoukk/tiktoken-go"
)

// pinnedSHA256 holds the digests OpenAI's tiktoken publishes for its BPE
// files, so a vendored copy can be proven identical to upstream.
var pinnedSHA256 = map[string]string{
	"o200k_base.tiktoken": "446a9538cb6c348e3516120d7c08b09f57c36495e2acfffe59a5bf8b0cfb1a2d",
}

type pinnedLoader struct{ dir string }

// PinnedLoader returns a tiktoken BPE loader that reads <dir>/<name>.tiktoken
// and never touches the network. It fails for a missing file, for an encoding
// with no pinned digest, and for a file whose SHA-256 differs from upstream.
// Install it with tiktoken.SetBpeLoader before the first encoding is loaded:
// tiktoken caches loaded encodings for the life of the process.
func PinnedLoader(dir string) tiktoken.BpeLoader { return pinnedLoader{dir: dir} }

func (l pinnedLoader) LoadTiktokenBpe(source string) (map[string]int, error) {
	name := path.Base(source)
	want, ok := pinnedSHA256[name]
	if !ok {
		return nil, fmt.Errorf("pinned tokenizer: no pinned SHA-256 for %s", name)
	}
	file := filepath.Join(l.dir, name)
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("pinned tokenizer: %w", err)
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != want {
		return nil, fmt.Errorf("pinned tokenizer: %s has SHA-256 %s, want %s", file, got, want)
	}
	return parseBpeRanks(data)
}

// parseBpeRanks reads the .tiktoken format: one "<base64 token> <rank>" per line.
func parseBpeRanks(data []byte) (map[string]int, error) {
	ranks := make(map[string]int, bytes.Count(data, []byte("\n")))
	for i, line := range bytes.Split(data, []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		tok, rank, ok := bytes.Cut(line, []byte(" "))
		if !ok {
			return nil, fmt.Errorf("pinned tokenizer: line %d: want \"<token> <rank>\"", i+1)
		}
		decoded, err := base64.StdEncoding.DecodeString(string(tok))
		if err != nil {
			return nil, fmt.Errorf("pinned tokenizer: line %d: %w", i+1, err)
		}
		n, err := strconv.Atoi(string(rank))
		if err != nil {
			return nil, fmt.Errorf("pinned tokenizer: line %d: %w", i+1, err)
		}
		ranks[string(decoded)] = n
	}
	return ranks, nil
}
