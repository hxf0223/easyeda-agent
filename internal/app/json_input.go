package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
)

var utf8BOM = []byte{0xef, 0xbb, 0xbf}

// stripUTF8BOM removes an optional leading UTF-8 byte-order mark (e.g. from
// Windows PowerShell 5.1 `Out-File -Encoding utf8`).
func stripUTF8BOM(b []byte) []byte {
	return bytes.TrimPrefix(b, utf8BOM)
}

// readUTF8File reads a UTF-8 text/JSON file and strips an optional leading BOM.
func readUTF8File(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return stripUTF8BOM(raw), nil
}

func readJSONFile[T any](path string) (T, error) {
	var zero T
	raw, err := readUTF8File(path)
	if err != nil {
		return zero, err
	}
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		return zero, fmt.Errorf("decode %s: %w", path, err)
	}
	return out, nil
}
