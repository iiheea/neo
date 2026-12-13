package rainui

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
)

// Record after the final scene sample; diagnostic file hashing is not included
// in the scene's measured CPU or resident-memory values.
func checkExecutableIdentity() (map[string]any, error) {
	path, err := os.Executable()
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return nil, err
	}
	return map[string]any{"path": path, "sha256": fmt.Sprintf("%x", h.Sum(nil))}, nil
}
