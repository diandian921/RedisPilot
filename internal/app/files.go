package app

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

func replaceFile(path string, data []byte) error {
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return errors.New("expected a regular file")
	}
	staged, err := stageFile(path, data)
	if err != nil {
		return err
	}
	defer os.Remove(staged)
	return os.Rename(staged, path)
}

func stageFile(path string, data []byte) (string, error) {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".redispilot-*")
	if err != nil {
		return "", err
	}

	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	if e := tmp.Close(); err == nil {
		err = e
	}
	if err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	return tmp.Name(), nil
}

// Serialize setup writers. External editors need not honor this lock. Check
// again after staging, then inspect the file actually displaced by the swap.
func commitConfig(path string, original, updated []byte, swap func(string, string) (string, error)) error {
	lock := path + ".redispilot.lock"
	if err := os.Mkdir(lock, 0700); err != nil {
		return fmt.Errorf("cannot lock client config: %w", err)
	}
	defer os.Remove(lock)
	staged, err := stageFile(path, updated)
	if err != nil {
		return err
	}
	if original == nil {
		defer os.Remove(staged)
		// Exclusive creation must not overwrite a file created after the preview.
		return os.Link(staged, path)
	}
	current, err := readConfig(path, maxLegacyConfigSize)
	if err != nil || current == nil || !bytes.Equal(current, original) {
		os.Remove(staged)
		return errConfig
	}
	prior, err := swap(staged, path)
	if err != nil {
		os.Remove(staged)
		return err
	}
	// Never blindly roll back over another editor's subsequent save.
	displaced, err := readConfig(prior, maxLegacyConfigSize)
	if err != nil || displaced == nil || !bytes.Equal(displaced, original) {
		return fmt.Errorf("concurrent save during setup: config changed, recover previous file at %s", prior)
	}
	return os.Remove(prior)
}
