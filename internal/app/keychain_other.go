//go:build (darwin && !cgo) || (!darwin && !linux && !windows)

package app

type systemVault struct{}

func (systemVault) get(string) (string, error) { return "", errSecret }
func (systemVault) put(string, string) error   { return errSecret }
func (systemVault) remove(string) error        { return errSecret }
