package registry

type AuthMethod string

const (
	NoAuth      AuthMethod = "none"
	Environment AuthMethod = "env"
	Keychain    AuthMethod = "keychain"
)

type Connection struct {
	WriteMode  string `json:"write_mode,omitempty"`
	DeleteMode string `json:"delete_mode,omitempty"`
	ID         string `json:"id"`
	Access     string `json:"access"`

	Name             string     `json:"name"`
	Address          string     `json:"address"`
	DB               int        `json:"db"`
	Prefix           string     `json:"prefix"`
	TLS              bool       `json:"tls"`
	PrivatePlaintext bool       `json:"private_plaintext,omitempty"`
	Username         string     `json:"username,omitempty"`
	Description      string     `json:"description,omitempty"`
	Auth             AuthMethod `json:"auth"`
	Revision         string     `json:"revision"`
}

// Summary is the entire public reader contract. Do not embed Connection.
type Summary struct {
	Name       string   `json:"name"`
	DB         int      `json:"db"`
	Prefix     string   `json:"prefix"`
	Operations []string `json:"operations"`
}
type Catalog struct {
	Connections []Summary `json:"connections"`
}
