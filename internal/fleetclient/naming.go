package fleetclient

// Naming describes ownership of the actual tmux session name.
type Naming struct {
	Mode string `json:"mode"`
	Name string `json:"name,omitempty"`
}

func (session Session) Naming() Naming {
	if session.NameMode == "automatic" {
		return Naming{Mode: "automatic"}
	}
	return Naming{Mode: session.NameMode, Name: session.Name}
}
