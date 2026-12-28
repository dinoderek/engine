package control

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
)

// Download reads the whole file that req, an archive-get or an
// initiative-file-get, names, chunk by chunk through call, and returns it once
// its size and hash match its record. It pins an initiative file's version on
// the first reply.
func Download(req Request, call func(Request) (Response, error)) ([]byte, ArchiveFile, error) {
	file := req.Body
	if req.File != nil {
		file = req.File.Name
	}
	var gz []byte
	var row ArchiveFile
	for {
		req.After = len(gz)
		resp, err := call(req)
		if err != nil {
			return nil, row, err
		}
		if req.File != nil && req.Version == 0 {
			if len(resp.Files) != 1 || resp.Files[0].Version < 1 {
				return nil, row, fmt.Errorf("the server sent no file version")
			}
			req.Version = resp.Files[0].Version
		}
		if resp.Blob == nil || resp.Blob.Offset != len(gz) || len(resp.Blob.Gzip) == 0 && len(gz) < resp.Blob.Total {
			return nil, row, fmt.Errorf("the server sent no part of %s from byte %d", file, len(gz))
		}
		row = resp.Blob.ArchiveFile
		gz = append(gz, resp.Blob.Gzip...)
		if len(gz) >= resp.Blob.Total {
			break
		}
	}
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return nil, row, err
	}
	data, err := io.ReadAll(io.LimitReader(zr, row.Size+1))
	if err != nil {
		return nil, row, err
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != row.Hash || int64(len(data)) != row.Size {
		return nil, row, fmt.Errorf("%s/%s arrived as %d bytes with hash %s, not the archived %d bytes with hash %s", req.ID, file, len(data), got, row.Size, row.Hash)
	}
	return data, row, nil
}
