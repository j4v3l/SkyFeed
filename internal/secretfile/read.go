// Package secretfile reads bounded local credentials, including mounted secrets.
package secretfile

import (
	"errors"
	"io"
	"os"
)

// Read accepts regular files and symlinks to regular files. Recheck the size
// while reading in case a file grew between the metadata check and the read.
func Read(path string, limit int64) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("credential must be a regular file")
	}
	if info.Size() > limit {
		return nil, errors.New("credential file is oversized")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("credential file is oversized")
	}
	return data, nil
}
