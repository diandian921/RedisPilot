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

	"github.com/diandian921/RedisPilot/internal/compat"
	"github.com/diandian921/RedisPilot/skills"
)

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
	digest := sha256.New()
	matches := true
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
		fmt.Fprintf(digest, "%s:%d:", name, len(data))
		digest.Write(data)
		matches = matches && string(data) == Body(name)
		count++
		return nil
	})
	if err == nil {
		if matches && count == len(paths)+1 {
			return version
		}
		if count == 1 || count == len(paths)+1 {
			if known := compat.PreviousSkill(fmt.Sprintf("%x", digest.Sum(nil))); known != "" {
				return known
			}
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
	backup := filepath.Join(filepath.Dir(root), "."+filepath.Base(root)+"-redispilot-backup-"+version)
	current := Identify(dir, version)
	if action == "check" {
		fmt.Printf("installed=%s available=%s backup=%s\n", current, version, Identify(backup, version))
		return nil
	}
	if action == "rollback" || action == "update" {
		if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
			return errors.New("atomic directory exchange requires macOS or Linux")
		}
		saved := Identify(backup, version)
		if action == "rollback" || saved != "absent" {
			if current == version && compat.IsPrevious(saved) {
				if action == "update" {
					return nil
				}
			} else if compat.IsPrevious(current) && saved == version {
				if action == "rollback" {
					return nil
				}
			} else {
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
	if current != "absent" && (!compat.IsPrevious(current) || action != "update") {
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
