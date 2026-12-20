package policy

type Action string

const (
	Inspect Action = "inspect"
	Read    Action = "read"
	Scan    Action = "scan"
	Set     Action = "set"
	HSet    Action = "hset"
	Delete  Action = "delete"
)

type Role string

const (
	Reader   Role = "reader"
	Operator Role = "operator"
	Manager  Role = "manager"
	Admin    Role = "admin"
)

func (r Role) CanWrite() bool  { return r == Operator || r == Admin }
func (r Role) CanManage() bool { return r == Manager || r == Admin }
