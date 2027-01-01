package control

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"strings"
	"unicode/utf8"
)

const knowledgeChunk = 64 << 10

var errKnowledgeBlob = errors.New("invalid initiative blob")

// Feed FTS one row per source so that tokenization (including Unicode
// case folding) and AND across distant terms never see a chunk boundary.
// At most one document per batch, bounded by the original upload limit.
func (s knowledgeSource) text(ctx context.Context, dir string) (string, error) {
	if s.Kind != "document" {
		return s.Body, nil
	}
	if !hashPattern.MatchString(s.Hash) || s.Size < 0 || s.Size > InitiativeFileLimit {
		return "", errKnowledgeBlob
	}
	f, err := os.Open(blobPath(dir, s.Hash))
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	z, err := gzip.NewReader(io.LimitReader(f, maxBlobSize))
	if err != nil {
		return "", err
	}
	defer func() { _ = z.Close() }()
	h := sha256.New()
	var b strings.Builder
	b.Grow(int(s.Size))
	buf := make([]byte, knowledgeChunk)
	reader := io.LimitReader(z, s.Size+1)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, err := reader.Read(buf)
		if int64(b.Len()+n) > s.Size {
			return "", errKnowledgeBlob
		}
		h.Write(buf[:n])
		b.Write(buf[:n])
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
	}
	if int64(b.Len()) != s.Size || hex.EncodeToString(h.Sum(nil)) != s.Hash {
		return "", errKnowledgeBlob
	}
	text := b.String()
	if !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return "", nil
	}
	return text, nil
}
