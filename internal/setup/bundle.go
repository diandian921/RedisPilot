package setup

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"redispilot/skills"
)

const Legacy = "1.0.0-rc.5"
const legacyDigest = "6b7a6ac5201869092465dd4a841333aa6c386e5d65074c907e35ca5f46da98e4"

func Paths() []string {
	paths, _ := fs.Glob(skills.Files, "redispilot/references/*.md")
	for i := range paths {
		paths[i] = strings.TrimPrefix(paths[i], "redispilot/")
	}
	return append([]string{"SKILL.md"}, paths...)
}
func Body(name string) string {
	data, err := skills.Files.ReadFile("redispilot/" + name)
	if err != nil {
		panic(err)
	}
	return string(data)
}

// Accept only exact, known trees. A custom file, symlink, extra directory
// or partially copied release is never eligible for replacement.
func Identify(dir, version string) string {
	st, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return "absent"
	}
	if err != nil || !st.IsDir() {
		return "custom"
	}
	paths := Paths()
	count := 0
	legacy := false
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == dir {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		name := filepath.ToSlash(rel)
		if name == "references" && d.IsDir() {
			count++
			return nil
		}
		if !d.Type().IsRegular() || !slices.Contains(paths, name) {
			return fs.ErrInvalid
		}
		info, err := d.Info()
		if err != nil || info.Size() > 1<<20 {
			return fs.ErrInvalid
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if name == "SKILL.md" && fmt.Sprintf("%x", sha256.Sum256(data)) == legacyDigest {
			legacy = true
		} else if string(data) != Body(name) {
			return fs.ErrInvalid
		}
		count++
		return nil
	})
	if err == nil {
		if legacy && count == 1 {
			return Legacy
		}
		if !legacy && count == len(paths)+1 {
			return version
		}
	}
	return "custom"
}

type Exchange func(string, string) (string, error)

func Manage(root, action, version string, swap Exchange) error {
	if root == "" {
		return errors.New("skill requires -out SKILLS_DIRECTORY")
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	dir := filepath.Join(root, "redispilot")
	backup := filepath.Join(filepath.Dir(root), "."+filepath.Base(root)+"-redispilot-backup")
	current := Identify(dir, version)
	if action == "check" {
		fmt.Printf("installed=%s available=%s backup=%s\n", current, version, Identify(backup, version))
		return nil
	}
	if action == "rollback" || action == "update" {
		if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
			return errors.New("atomic directory exchange requires macOS or Linux")
		}
		if action == "rollback" || Identify(backup, version) != "absent" {
			from, to := version, Legacy
			if action == "update" {
				from, to = to, from
			}
			if current == to {
				return nil
			}
			if current != from || Identify(backup, version) != to {
				return errors.New("unexpected skill or backup")
			}
			_, err = swap(backup, dir)
			return err
		}
	} else if action != "install" {
		return fs.ErrInvalid
	}
	if current == version {
		return nil
	}
	if current != "absent" && (current != Legacy || action != "update") {
		return errors.New("unknown or customized skill; refusing to overwrite")
	}
	if err = os.MkdirAll(root, 0700); err != nil {
		return err
	}
	// The backup is a sibling of the discovery root, never another Skill.
	stage := backup
	if current == "absent" {
		stage, err = os.MkdirTemp(root, ".redispilot-")
	} else {
		err = os.Mkdir(stage, 0700)
	}
	if err != nil {
		return err
	}
	keep := false
	defer func() {
		if !keep {
			os.RemoveAll(stage)
		}
	}()
	if err = os.Mkdir(filepath.Join(stage, "references"), 0700); err != nil {
		return err
	}
	for _, name := range Paths() {
		if err = os.WriteFile(filepath.Join(stage, name), []byte(Body(name)), 0600); err != nil {
			return err
		}
	}
	if Identify(stage, version) != version || Identify(dir, version) != current {
		return errors.New("skill changed during staging")
	}
	if current == "absent" {
		return os.Rename(stage, dir)
	}
	_, err = swap(stage, dir)
	keep = err == nil
	return err
}
