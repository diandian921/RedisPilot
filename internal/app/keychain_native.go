//go:build linux || windows

package app

import "github.com/zalando/go-keyring"

type systemVault struct{}

const vaultService = "RedisPilot"

func (systemVault) get(id string) (string, error) {
	value, err := keyring.Get(vaultService, id)
	if err != nil || value == "" || len(value) > 4096 {
		return "", errSecret
	}
	return value, nil
}
func (systemVault) put(id, value string) error {
	if value == "" || len(value) > 4096 || keyring.Set(vaultService, id, value) != nil {
		return errSecret
	}
	return nil
}
func (systemVault) remove(id string) error {
	if keyring.Delete(vaultService, id) != nil {
		return errSecret
	}
	return nil
}
